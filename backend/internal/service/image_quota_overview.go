package service

import (
	"context"
	"sort"
	"time"
)

// AccountImageQuotaState is what one account's image allowance looks like to
// an operator. It is deliberately not a percentage: upstream never states a
// limit (limit_total is null on every production row) and the observed `used`
// at exhaustion ranges 1-8, so any denominator would be invented.
type AccountImageQuotaState struct {
	AccountID int64      `json:"account_id"`
	BackendID string     `json:"backend_id"`
	Used      *int       `json:"used,omitempty"`
	Remaining *int       `json:"remaining,omitempty"`
	ResetsAt  *time.Time `json:"resets_at,omitempty"`
	// Confidence says whether ResetsAt came from upstream or from our own
	// estimate, so the UI can avoid presenting a guess as a fact.
	Confidence string `json:"confidence,omitempty"`
	// LastErrorCode is why the window was opened, e.g. chatgpt_web_quota_exhausted.
	LastErrorCode string `json:"last_error_code,omitempty"`
	// WindowStartedAt is when the current allowance window opened, for an
	// account that still has room in it.
	WindowStartedAt *time.Time `json:"window_started_at,omitempty"`
	// Availability is the single word the table shows: available, cooling,
	// disabled or blocked.
	Availability string `json:"availability"`
	// DisabledReason distinguishes an account the operator switched off from
	// one the gateway errored out. It is taken straight from the account's
	// status: we have no structured record of *why* it errored, so nothing
	// here may claim a cause the data does not prove.
	DisabledReason string `json:"disabled_reason,omitempty"`
	// ErrorMessage is passed through verbatim for a disabled account.
	ErrorMessage string `json:"error_message,omitempty"`
}

const (
	ImageQuotaAvailabilityAvailable = "available"
	ImageQuotaAvailabilityCooling   = "cooling"
	ImageQuotaAvailabilityDisabled  = "disabled"
	ImageQuotaAvailabilityBlocked   = "blocked"
)

// ImageQuotaRecoveryPoint is one step of "how many accounts are usable by then".
type ImageQuotaRecoveryPoint struct {
	At         time.Time `json:"at"`
	Cumulative int       `json:"cumulative"`
}

// ImageQuotaPoolSummary answers the question this whole feature exists for:
// how much drawing capacity is there right now, and when does more come back.
type ImageQuotaPoolSummary struct {
	BackendID   string                    `json:"backend_id"`
	Total       int                       `json:"total"`
	Available   int                       `json:"available"`
	Cooling     int                       `json:"cooling"`
	Disabled    int                       `json:"disabled"`
	Blocked     int                       `json:"blocked"`
	NextResetAt *time.Time                `json:"next_reset_at,omitempty"`
	Recovery    []ImageQuotaRecoveryPoint `json:"recovery"`
	// Eligible is false when the group does not route this backend at all, in
	// which case the counts describe nothing the group can actually use and
	// the panel should not be shown.
	Eligible bool `json:"eligible"`
}

// ImageQuotaOverview is one response serving both views: the per-account rows
// the accounts table renders, and the pool summary above it.
//
// Accounts holds one entry per account this backend can serve, always — an
// entry whose Used and ResetsAt are absent has simply never been observed,
// which means usable. An account missing from the map is one the backend
// cannot serve at all (wrong platform or credential type), and the table shows
// nothing for it rather than a state it does not have.
type ImageQuotaOverview struct {
	Accounts map[int64]*AccountImageQuotaState `json:"accounts"`
	Summary  ImageQuotaPoolSummary             `json:"summary"`
}

// imageQuotaRecoveryHorizons are the points the recovery timeline reports,
// chosen to show both the next hour and the long tail: production reset times
// ran from 10 minutes to 4 hours out.
var imageQuotaRecoveryHorizons = []time.Duration{
	0, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour,
}

// BuildImageQuotaOverview turns the accounts and their quota windows into what
// the admin UI shows. It takes already-loaded accounts so the caller controls
// scoping (a group, a page, a filter) and this stays a pure function.
//
// supports decides which accounts this backend can serve at all; a nil func
// accepts every account. Counting an account the backend could never serve
// would inflate "available" in a mixed group, where most accounts are not
// OpenAI OAuth at all.
func BuildImageQuotaOverview(accounts []*Account, windows map[int64]*AccountImageQuotaWindow, backendID string, now time.Time, supports func(*Account) bool) *ImageQuotaOverview {
	overview := &ImageQuotaOverview{
		Accounts: make(map[int64]*AccountImageQuotaState, len(accounts)),
		Summary:  ImageQuotaPoolSummary{BackendID: backendID, Eligible: true},
	}
	resetTimes := make([]time.Time, 0, len(accounts))

	for _, account := range accounts {
		if account == nil {
			continue
		}
		if supports != nil && !supports(account) {
			continue
		}
		overview.Summary.Total++
		state := &AccountImageQuotaState{AccountID: account.ID, BackendID: backendID}
		if window := windows[account.ID]; window != nil {
			state.Used = window.Used
			state.Remaining = window.Remaining
			state.ResetsAt = window.ResetsAt
			state.WindowStartedAt = window.WindowStartedAt
			state.Confidence = window.Confidence
			state.LastErrorCode = window.LastErrorCode
		}

		switch {
		case !account.IsActive():
			state.Availability = ImageQuotaAvailabilityDisabled
			state.DisabledReason = account.Status
			state.ErrorMessage = account.ErrorMessage
			overview.Summary.Disabled++
		case account.TempUnschedulableUntil != nil && account.TempUnschedulableUntil.After(now):
			state.Availability = ImageQuotaAvailabilityBlocked
			overview.Summary.Blocked++
		case windows[account.ID] != nil && ImageQuotaExhausted(windows[account.ID], now):
			state.Availability = ImageQuotaAvailabilityCooling
			overview.Summary.Cooling++
			if resetsAt := windows[account.ID].ResetsAt; resetsAt != nil {
				resetTimes = append(resetTimes, *resetsAt)
			}
		default:
			state.Availability = ImageQuotaAvailabilityAvailable
			overview.Summary.Available++
		}
		overview.Accounts[account.ID] = state
	}

	sort.Slice(resetTimes, func(i, j int) bool { return resetTimes[i].Before(resetTimes[j]) })
	if len(resetTimes) > 0 {
		next := resetTimes[0]
		overview.Summary.NextResetAt = &next
	}

	// Cumulative usable count at each horizon: everything already available,
	// plus every cooling account whose window has reset by then. Disabled and
	// blocked accounts never recover on their own and are excluded.
	overview.Summary.Recovery = make([]ImageQuotaRecoveryPoint, 0, len(imageQuotaRecoveryHorizons))
	for _, horizon := range imageQuotaRecoveryHorizons {
		at := now.Add(horizon)
		recovered := sort.Search(len(resetTimes), func(i int) bool { return resetTimes[i].After(at) })
		overview.Summary.Recovery = append(overview.Summary.Recovery, ImageQuotaRecoveryPoint{
			At:         at,
			Cumulative: overview.Summary.Available + recovered,
		})
	}
	return overview
}

// ImageQuotaOverviewLister is the repository read this needs.
type ImageQuotaOverviewLister interface {
	ListImageQuotaWindows(ctx context.Context, accountIDs []int64, backendID string) (map[int64]*AccountImageQuotaWindow, error)
}

// ImageQuotaOverview assembles the pool view for a set of accounts the caller
// has already scoped to a group that routes this backend. Use
// ImageQuotaRowStates for per-account rows, whose scope is the table's filter
// rather than a routing group.
//
// The repository read is reached through an optional interface rather than
// ImageQuotaRepository itself, because this is an admin read and the gateway's
// hot-path contract should not grow for it.
func (s *OpenAIGatewayService) ImageQuotaOverview(ctx context.Context, accounts []*Account, backendID string) (*ImageQuotaOverview, error) {
	backendID = imageBackendIDOrDefault(backendID)
	return s.imageQuotaOverview(ctx, accounts, backendID, s.imageBackendSupportsAccount(backendID))
}

// ImageQuotaRowStates is the per-account view the admin table renders. It
// differs from ImageQuotaOverview in one way: an account is reported only when
// one of its own groups routes this backend.
//
// The backend's SupportsAccount knows only platform and credential type, which
// is the right test for a pool already scoped to a routing group. A row
// request is not scoped that way — the table may show any page of any filter —
// so without this an OpenAI OAuth account in a group that never draws would be
// reported as "available", claiming image capacity that no request can reach.
//
// This reads account.Groups, which the admin account read populates together
// with each group's policy, so it costs no extra query.
func (s *OpenAIGatewayService) ImageQuotaRowStates(ctx context.Context, accounts []*Account, backendID string) (*ImageQuotaOverview, error) {
	backendID = imageBackendIDOrDefault(backendID)
	return s.imageQuotaOverview(ctx, accounts, backendID, s.imageBackendRoutesAccount(backendID))
}

func imageBackendIDOrDefault(backendID string) string {
	if backendID == "" {
		return ImageBackendChatGPTWeb
	}
	return backendID
}

func (s *OpenAIGatewayService) imageQuotaOverview(ctx context.Context, accounts []*Account, backendID string, supports func(*Account) bool) (*ImageQuotaOverview, error) {
	now := time.Now()
	if s == nil || s.imageQuotaRepo == nil || len(accounts) == 0 {
		return BuildImageQuotaOverview(accounts, nil, backendID, now, supports), nil
	}
	lister, ok := s.imageQuotaRepo.(ImageQuotaOverviewLister)
	if !ok {
		return BuildImageQuotaOverview(accounts, nil, backendID, now, supports), nil
	}
	ids := make([]int64, 0, len(accounts))
	for _, account := range accounts {
		if account != nil {
			ids = append(ids, account.ID)
		}
	}
	windows, err := lister.ListImageQuotaWindows(ctx, ids, backendID)
	if err != nil {
		return nil, err
	}
	return BuildImageQuotaOverview(accounts, windows, backendID, now, supports), nil
}

// imageBackendSupportsAccount returns the backend's own eligibility test, so
// the overview counts exactly the accounts the router would consider rather
// than a copy of that rule that can drift from it.
func (s *OpenAIGatewayService) imageBackendSupportsAccount(backendID string) func(*Account) bool {
	if s == nil {
		return nil
	}
	registry := s.defaultImageBackendRegistry()
	if registry == nil {
		return nil
	}
	backend, ok := registry.Get(backendID)
	if !ok || backend == nil {
		return nil
	}
	return backend.SupportsAccount
}

// imageBackendRoutesAccount narrows the backend's own eligibility test to
// accounts that sit in at least one group routing this backend.
//
// An account in no group is never a candidate: the scheduler picks from the
// requesting group's pool, and a request with no group gets no gate, under
// which chatgpt_web — being opt-in — is not a candidate at all.
func (s *OpenAIGatewayService) imageBackendRoutesAccount(backendID string) func(*Account) bool {
	supports := s.imageBackendSupportsAccount(backendID)
	return func(account *Account) bool {
		if account == nil {
			return false
		}
		if supports != nil && !supports(account) {
			return false
		}
		return accountGroupRoutesImageBackend(account, backendID)
	}
}

func accountGroupRoutesImageBackend(account *Account, backendID string) bool {
	if account == nil {
		return false
	}
	for _, group := range account.Groups {
		if GroupRoutesImageBackend(group, backendID) {
			return true
		}
	}
	return false
}

// GroupRoutesImageBackend reports whether the group's policy orders this
// backend at all. A group that does not route it has no pool to show.
func GroupRoutesImageBackend(group *Group, backendID string) bool {
	if group == nil {
		return false
	}
	policy := parseImageBackendPolicy(group.ImageBackendPolicy)
	if policy == nil {
		return false
	}
	for _, disabled := range policy.Disabled {
		if disabled == backendID {
			return false
		}
	}
	// chatgpt_web is opt-in, so presence in the order list is what enables it;
	// the other backends are candidates unless disabled.
	if backendID == ImageBackendChatGPTWeb {
		return policyContains(policy.Order, backendID)
	}
	return true
}

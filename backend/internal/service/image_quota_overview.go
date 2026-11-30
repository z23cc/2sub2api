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
	// Availability is the single word the table shows: available, cooling,
	// disabled or blocked.
	Availability string `json:"availability"`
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
}

// ImageQuotaOverview is one response serving both views: the per-account rows
// the accounts table renders, and the pool summary above it.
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
func BuildImageQuotaOverview(accounts []*Account, windows map[int64]*AccountImageQuotaWindow, backendID string, now time.Time) *ImageQuotaOverview {
	overview := &ImageQuotaOverview{
		Accounts: make(map[int64]*AccountImageQuotaState, len(accounts)),
		Summary:  ImageQuotaPoolSummary{BackendID: backendID, Total: len(accounts)},
	}
	resetTimes := make([]time.Time, 0, len(accounts))

	for _, account := range accounts {
		if account == nil {
			continue
		}
		state := &AccountImageQuotaState{AccountID: account.ID, BackendID: backendID}
		if window := windows[account.ID]; window != nil {
			state.Used = window.Used
			state.Remaining = window.Remaining
			state.ResetsAt = window.ResetsAt
			state.Confidence = window.Confidence
			state.LastErrorCode = window.LastErrorCode
		}

		switch {
		case !account.IsActive():
			state.Availability = ImageQuotaAvailabilityDisabled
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

// ImageQuotaOverview assembles the admin view for a set of accounts: one row
// per account plus the pool summary above the table.
//
// The repository read is reached through an optional interface rather than
// ImageQuotaRepository itself, because this is an admin read and the gateway's
// hot-path contract should not grow for it.
func (s *OpenAIGatewayService) ImageQuotaOverview(ctx context.Context, accounts []*Account, backendID string) (*ImageQuotaOverview, error) {
	if backendID == "" {
		backendID = ImageBackendChatGPTWeb
	}
	now := time.Now()
	if s == nil || s.imageQuotaRepo == nil || len(accounts) == 0 {
		return BuildImageQuotaOverview(accounts, nil, backendID, now), nil
	}
	lister, ok := s.imageQuotaRepo.(ImageQuotaOverviewLister)
	if !ok {
		return BuildImageQuotaOverview(accounts, nil, backendID, now), nil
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
	return BuildImageQuotaOverview(accounts, windows, backendID, now), nil
}

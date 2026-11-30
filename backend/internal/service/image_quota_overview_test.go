//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func quotaAccount(id int64) *Account {
	return &Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive}
}

func exhaustedWindow(accountID int64, resetsAt time.Time, used int) *AccountImageQuotaWindow {
	zero := 0
	return &AccountImageQuotaWindow{
		AccountID: accountID, BackendID: ImageBackendChatGPTWeb, QuotaKind: ImageQuotaKindWebImage,
		Remaining: &zero, Used: &used, ResetsAt: &resetsAt,
		Confidence: ImageQuotaConfidenceAuthoritative, LastErrorCode: chatgptWebQuotaExhaustedReason,
	}
}

// An account the gateway has never observed has no row. That must read as
// usable, not as exhausted - the same rule the scheduler follows (D4).
func TestOverview_NoWindowMeansAvailable(t *testing.T) {
	now := time.Now()
	accounts := []*Account{quotaAccount(1), quotaAccount(2)}

	overview := BuildImageQuotaOverview(accounts, nil, ImageBackendChatGPTWeb, now, nil)

	require.Equal(t, 2, overview.Summary.Total)
	require.Equal(t, 2, overview.Summary.Available)
	require.Equal(t, 0, overview.Summary.Cooling)
	require.Equal(t, ImageQuotaAvailabilityAvailable, overview.Accounts[1].Availability)
	require.Nil(t, overview.Accounts[1].Used, "nothing observed means nothing claimed")
}

func TestOverview_CountsEachStateSeparately(t *testing.T) {
	now := time.Now()
	blockedUntil := now.Add(10 * time.Minute)

	cooling := quotaAccount(10)
	available := quotaAccount(11)
	disabled := quotaAccount(12)
	disabled.Status = "error"
	blocked := quotaAccount(13)
	blocked.TempUnschedulableUntil = &blockedUntil

	windows := map[int64]*AccountImageQuotaWindow{
		10: exhaustedWindow(10, now.Add(90*time.Minute), 3),
		// A window whose reset has already passed is not cooling any more.
		11: exhaustedWindow(11, now.Add(-time.Minute), 2),
	}

	overview := BuildImageQuotaOverview(
		[]*Account{cooling, available, disabled, blocked}, windows, ImageBackendChatGPTWeb, now, nil)

	require.Equal(t, 4, overview.Summary.Total)
	require.Equal(t, 1, overview.Summary.Cooling)
	require.Equal(t, 1, overview.Summary.Available)
	require.Equal(t, 1, overview.Summary.Disabled)
	require.Equal(t, 1, overview.Summary.Blocked)

	require.Equal(t, ImageQuotaAvailabilityCooling, overview.Accounts[10].Availability)
	require.Equal(t, ImageQuotaAvailabilityAvailable, overview.Accounts[11].Availability)
	require.Equal(t, ImageQuotaAvailabilityDisabled, overview.Accounts[12].Availability)
	require.Equal(t, ImageQuotaAvailabilityBlocked, overview.Accounts[13].Availability)

	// The per-account numbers are carried through untouched.
	require.Equal(t, 3, *overview.Accounts[10].Used)
	require.Equal(t, ImageQuotaConfidenceAuthoritative, overview.Accounts[10].Confidence)
	require.Equal(t, chatgptWebQuotaExhaustedReason, overview.Accounts[10].LastErrorCode)
}

// The timeline is the answer to "when can we draw again", which is the
// question this feature exists for.
func TestOverview_RecoveryTimelineIsCumulative(t *testing.T) {
	now := time.Now()
	accounts := []*Account{}
	windows := map[int64]*AccountImageQuotaWindow{}
	// 3 accounts back within the hour, 2 in three hours, 1 free already.
	for i, in := range []time.Duration{30 * time.Minute, 45 * time.Minute, 50 * time.Minute, 3 * time.Hour, 3 * time.Hour} {
		id := int64(100 + i)
		accounts = append(accounts, quotaAccount(id))
		windows[id] = exhaustedWindow(id, now.Add(in), 3)
	}
	accounts = append(accounts, quotaAccount(200)) // no window: usable now

	overview := BuildImageQuotaOverview(accounts, windows, ImageBackendChatGPTWeb, now, nil)

	require.Equal(t, 1, overview.Summary.Available)
	require.Equal(t, 5, overview.Summary.Cooling)
	require.NotNil(t, overview.Summary.NextResetAt)
	require.Equal(t, now.Add(30*time.Minute), *overview.Summary.NextResetAt)

	// horizons: now, +1h, +2h, +4h, +8h
	require.Len(t, overview.Summary.Recovery, 5)
	require.Equal(t, 1, overview.Summary.Recovery[0].Cumulative, "only the unobserved account is usable now")
	require.Equal(t, 4, overview.Summary.Recovery[1].Cumulative, "+1h: three windows have reset")
	require.Equal(t, 4, overview.Summary.Recovery[2].Cumulative, "+2h: nothing new")
	require.Equal(t, 6, overview.Summary.Recovery[3].Cumulative, "+4h: the whole pool is back")
	require.Equal(t, 6, overview.Summary.Recovery[4].Cumulative)
}

// A disabled account does not come back on its own, so counting it as future
// capacity would overstate what the pool will recover to.
func TestOverview_RecoveryExcludesDisabledAndBlocked(t *testing.T) {
	now := time.Now()
	blockedUntil := now.Add(5 * time.Minute)
	disabled := quotaAccount(301)
	disabled.Status = "error"
	blocked := quotaAccount(302)
	blocked.TempUnschedulableUntil = &blockedUntil

	overview := BuildImageQuotaOverview([]*Account{disabled, blocked}, nil, ImageBackendChatGPTWeb, now, nil)

	for _, point := range overview.Summary.Recovery {
		require.Equal(t, 0, point.Cumulative,
			"neither state recovers by itself, so the pool never grows")
	}
	require.Nil(t, overview.Summary.NextResetAt)
}

// Nothing in the overview invents a limit: upstream never states one.
func TestOverview_NeverFabricatesALimit(t *testing.T) {
	now := time.Now()
	window := exhaustedWindow(1, now.Add(time.Hour), 3)
	require.Nil(t, window.LimitTotal, "precondition: production rows carry no limit")

	overview := BuildImageQuotaOverview([]*Account{quotaAccount(1)}, map[int64]*AccountImageQuotaWindow{1: window},
		ImageBackendChatGPTWeb, now, nil)

	state := overview.Accounts[1]
	require.Equal(t, 3, *state.Used)
	require.Equal(t, 0, *state.Remaining)
	// There is deliberately no utilization/percentage field to populate.
	require.Equal(t, ImageBackendChatGPTWeb, state.BackendID)
}

func TestOverview_DefaultsBackendAndToleratesNilAccounts(t *testing.T) {
	now := time.Now()
	overview := BuildImageQuotaOverview([]*Account{nil, quotaAccount(5)}, nil, ImageBackendChatGPTWeb, now, nil)
	require.Equal(t, 1, overview.Summary.Available)
	require.Len(t, overview.Accounts, 1)

	empty := BuildImageQuotaOverview(nil, nil, ImageBackendChatGPTWeb, now, nil)
	require.Equal(t, 0, empty.Summary.Total)
	require.Len(t, empty.Summary.Recovery, len(imageQuotaRecoveryHorizons))
}

// A mixed group holds accounts this backend can never serve. Counting them as
// available would overstate the pool the operator is looking at.
func TestOverview_SkipsAccountsTheBackendCannotServe(t *testing.T) {
	now := time.Now()
	oauth := quotaAccount(1)
	apiKey := quotaAccount(2)
	apiKey.Type = AccountTypeAPIKey
	anthropic := quotaAccount(3)
	anthropic.Platform = PlatformAnthropic

	supports := (&chatgptWebImageBackend{}).SupportsAccount
	overview := BuildImageQuotaOverview([]*Account{oauth, apiKey, anthropic}, nil,
		ImageBackendChatGPTWeb, now, supports)

	require.Equal(t, 1, overview.Summary.Total, "only the OAuth account counts")
	require.Equal(t, 1, overview.Summary.Available)
	require.Len(t, overview.Accounts, 1)
	require.Contains(t, overview.Accounts, int64(1))
	require.NotContains(t, overview.Accounts, int64(2), "absent means the backend cannot serve it")
	require.NotContains(t, overview.Accounts, int64(3))
}

func TestOverview_DisabledCarriesReasonWithoutGuessingCause(t *testing.T) {
	now := time.Now()
	errored := quotaAccount(7)
	errored.Status = "error"
	errored.ErrorMessage = "Authentication failed (401): invalid or expired credentials"

	overview := BuildImageQuotaOverview([]*Account{errored}, nil, ImageBackendChatGPTWeb, now, nil)
	state := overview.Accounts[7]
	require.Equal(t, ImageQuotaAvailabilityDisabled, state.Availability)
	require.Equal(t, "error", state.DisabledReason, "straight from status, never inferred")
	require.Equal(t, errored.ErrorMessage, state.ErrorMessage)
}

// A row request is not scoped to a routing group, so platform and credential
// type alone are not enough: a paid OAuth account in a group that never draws
// would otherwise be reported as image capacity no request can reach.
func TestOverview_RowsOnlyCoverAccountsWhoseGroupRoutesTheBackend(t *testing.T) {
	now := time.Now()
	routing := &Group{ID: 3, ImageBackendPolicy: map[string][]string{"order": {ImageBackendChatGPTWeb}}}
	other := &Group{ID: 2}

	drawing := quotaAccount(1)
	drawing.Groups = []*Group{other, routing} // one routing group is enough
	paid := quotaAccount(2)
	paid.Groups = []*Group{other}
	ungrouped := quotaAccount(3)

	supports := func(account *Account) bool {
		return accountGroupRoutesImageBackend(account, ImageBackendChatGPTWeb)
	}
	overview := BuildImageQuotaOverview([]*Account{drawing, paid, ungrouped}, nil,
		ImageBackendChatGPTWeb, now, supports)

	require.Equal(t, 1, overview.Summary.Total)
	require.Contains(t, overview.Accounts, int64(1))
	require.NotContains(t, overview.Accounts, int64(2), "its group does not route chatgpt_web")
	require.NotContains(t, overview.Accounts, int64(3), "no group means no gate, and chatgpt_web is opt-in")
}

func TestGroupRoutesImageBackend(t *testing.T) {
	routed := &Group{ID: 3, ImageBackendPolicy: map[string][]string{
		"order":    {ImageBackendChatGPTWeb},
		"disabled": {ImageBackendOpenAICodexDirect},
	}}
	require.True(t, GroupRoutesImageBackend(routed, ImageBackendChatGPTWeb))
	require.False(t, GroupRoutesImageBackend(routed, ImageBackendOpenAICodexDirect),
		"explicitly disabled")

	// chatgpt_web is opt-in: a group with no policy does not route it.
	require.False(t, GroupRoutesImageBackend(&Group{ID: 2}, ImageBackendChatGPTWeb))
	require.False(t, GroupRoutesImageBackend(nil, ImageBackendChatGPTWeb))
}

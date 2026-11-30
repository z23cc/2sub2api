package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// ImageBackend is one upstream way to produce an image. Backends only
// generate; account-state writes stay with the shared error handlers so
// every backend punishes accounts the same way.
type ImageBackend interface {
	ID() string
	SupportsAccount(account *Account) bool
	Generate(ctx context.Context, c *gin.Context, in *ImageGenerateInput) (*OpenAIForwardResult, error)
}

type ImageGenerateInput struct {
	Account     *Account
	Body        []byte
	Parsed      *OpenAIImagesRequest
	MappedModel string
	Fields      ChannelUsageFields
}

// ErrImageBackendFallback means this backend declines and the router may
// try the next candidate for the same account (ExcelBPS unsupported
// shapes keep their long-standing fall-through to Codex).
var ErrImageBackendFallback = errors.New("image backend fallback")

var ErrNoImageBackendAvailable = errors.New("no image backend available for account")

type ImageBackendRegistry struct {
	backends map[string]ImageBackend
	order    []string
}

func NewImageBackendRegistry(backends ...ImageBackend) *ImageBackendRegistry {
	r := &ImageBackendRegistry{backends: make(map[string]ImageBackend, len(backends))}
	for _, backend := range backends {
		if backend == nil || strings.TrimSpace(backend.ID()) == "" {
			continue
		}
		if _, exists := r.backends[backend.ID()]; exists {
			continue
		}
		r.backends[backend.ID()] = backend
		r.order = append(r.order, backend.ID())
	}
	return r
}

func (r *ImageBackendRegistry) Get(id string) (ImageBackend, bool) {
	if r == nil {
		return nil, false
	}
	backend, ok := r.backends[id]
	return backend, ok
}

func (r *ImageBackendRegistry) IDs() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.order...)
}

// ImageBackendPolicy is a group's backend preference: Order lists
// preferred backend IDs first, Disabled removes backends entirely.
type ImageBackendPolicy struct {
	Order    []string
	Disabled []string
}

func parseImageBackendPolicy(raw map[string][]string) *ImageBackendPolicy {
	if len(raw) == 0 {
		return nil
	}
	policy := &ImageBackendPolicy{Order: raw["order"], Disabled: raw["disabled"]}
	if len(policy.Order) == 0 && len(policy.Disabled) == 0 {
		return nil
	}
	return policy
}

func (p *ImageBackendPolicy) disabledSet() map[string]struct{} {
	set := make(map[string]struct{}, len(p.DisabledOrNil()))
	for _, id := range p.DisabledOrNil() {
		set[id] = struct{}{}
	}
	return set
}

func (p *ImageBackendPolicy) DisabledOrNil() []string {
	if p == nil {
		return nil
	}
	return p.Disabled
}

func (p *ImageBackendPolicy) OrderOrNil() []string {
	if p == nil {
		return nil
	}
	return p.Order
}

func imageBackendIDs(backends []ImageBackend) []string {
	ids := make([]string, 0, len(backends))
	for _, backend := range backends {
		ids = append(ids, backend.ID())
	}
	return ids
}

// --- Built-in backends ---

type openAIAPIImageBackend struct{ svc *OpenAIGatewayService }

func NewOpenAIAPIImageBackend(svc *OpenAIGatewayService) ImageBackend {
	return &openAIAPIImageBackend{svc: svc}
}
func (b *openAIAPIImageBackend) ID() string { return ImageBackendOpenAIAPI }
func (b *openAIAPIImageBackend) SupportsAccount(account *Account) bool {
	return account != nil && account.Type == AccountTypeAPIKey
}
func (b *openAIAPIImageBackend) Generate(ctx context.Context, c *gin.Context, in *ImageGenerateInput) (*OpenAIForwardResult, error) {
	result, err := b.svc.forwardOpenAIImagesAPIKey(ctx, c, in.Account, in.Body, in.Parsed, in.MappedModel, in.Fields)
	stampImageBackendResult(result, b.ID())
	return result, err
}

func stampImageBackendResult(result *OpenAIForwardResult, backendID string) {
	if result != nil && result.ImageBackend == "" {
		result.ImageBackend = backendID
	}
}

type openAICodexImageBackend struct{ svc *OpenAIGatewayService }

func NewOpenAICodexImageBackend(svc *OpenAIGatewayService) ImageBackend {
	return &openAICodexImageBackend{svc: svc}
}
func (b *openAICodexImageBackend) ID() string { return ImageBackendOpenAICodexDirect }
func (b *openAICodexImageBackend) SupportsAccount(account *Account) bool {
	return account != nil && (account.Type == AccountTypeOAuth || account.Type == AccountTypeSetupToken)
}
func (b *openAICodexImageBackend) Generate(ctx context.Context, c *gin.Context, in *ImageGenerateInput) (*OpenAIForwardResult, error) {
	// The OAuth forwarder covers both the direct Codex images endpoint and
	// its Responses-tool fallback; quota/observability still distinguish
	// them by upstream endpoint. The routed marker stops the forwarder
	// from re-entering the ExcelBPS branch the router already ordered.
	result, err := b.svc.forwardOpenAIImagesOAuth(withImageBackendRouted(ctx), c, in.Account, in.Parsed, in.MappedModel)
	stampImageBackendResult(result, b.ID())
	return result, err
}

type excelBPSImageBackend struct{ svc *OpenAIGatewayService }

func NewExcelBPSImageBackend(svc *OpenAIGatewayService) ImageBackend {
	return &excelBPSImageBackend{svc: svc}
}
func (b *excelBPSImageBackend) ID() string { return ImageBackendExcelBPS }
func (b *excelBPSImageBackend) SupportsAccount(account *Account) bool {
	return account != nil && (account.Type == AccountTypeOAuth || account.Type == AccountTypeSetupToken)
}
func (b *excelBPSImageBackend) Generate(ctx context.Context, c *gin.Context, in *ImageGenerateInput) (*OpenAIForwardResult, error) {
	requestModel := strings.TrimSpace(in.Parsed.Model)
	if mapped := strings.TrimSpace(in.MappedModel); mapped != "" {
		requestModel = mapped
	}
	upstreamModel := in.Account.GetMappedModel(requestModel)
	result, fallback, err := b.svc.forwardExcelBPSImages(ctx, c, in.Account, in.Parsed, requestModel, upstreamModel, time.Now())
	if fallback {
		return nil, ErrImageBackendFallback
	}
	stampImageBackendResult(result, b.ID())
	return result, err
}

type imageBackendRoutedContextKey struct{}

func withImageBackendRouted(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, imageBackendRoutedContextKey{}, true)
}

func imageBackendRouted(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	routed, _ := ctx.Value(imageBackendRoutedContextKey{}).(bool)
	return routed
}

// defaultImageBackendRegistry registers the backends that exist today.
func (s *OpenAIGatewayService) defaultImageBackendRegistry() *ImageBackendRegistry {
	return NewImageBackendRegistry(
		NewOpenAIAPIImageBackend(s),
		NewOpenAICodexImageBackend(s),
		NewExcelBPSImageBackend(s),
		NewChatGPTWebImageBackend(s),
	)
}

func (s *OpenAIGatewayService) imageBackendRouterEnabled(ctx context.Context) bool {
	if s == nil || s.settingService == nil {
		return false
	}
	return s.settingService.ImageBackendRouterEnabled(ctx)
}

// imageBackendCandidates resolves the ordered backends for one account:
// account type gives the default set, ExcelBPS goes first when eligible,
// and the group policy can disable or reorder.
func (s *OpenAIGatewayService) imageBackendCandidates(account *Account, parsed *OpenAIImagesRequest, policy *ImageBackendPolicy) []ImageBackend {
	if account == nil || parsed == nil {
		return nil
	}
	registry := s.defaultImageBackendRegistry()
	var ids []string
	switch account.Type {
	case AccountTypeAPIKey:
		ids = []string{ImageBackendOpenAIAPI}
	case AccountTypeOAuth, AccountTypeSetupToken:
		ids = []string{ImageBackendOpenAICodexDirect}
		requestModel := strings.TrimSpace(parsed.Model)
		if account.IsExcelBPSImagesEnabledForModel(requestModel) && excelBPSImagesUnsupportedReason(parsed) == "" {
			ids = []string{ImageBackendExcelBPS, ImageBackendOpenAICodexDirect}
		}
		// chatgpt_web is opt-in: only included when the group policy orders it,
		// and only for requests the web interface can actually honour.
		if policy != nil && policyContains(policy.Order, ImageBackendChatGPTWeb) &&
			chatgptWebUnsupportedReason(parsed) == "" {
			ids = append(ids, ImageBackendChatGPTWeb)
		}
	default:
		return nil
	}
	if policy != nil {
		disabled := policy.disabledSet()
		filtered := ids[:0]
		for _, id := range ids {
			if _, off := disabled[id]; !off {
				filtered = append(filtered, id)
			}
		}
		ids = filtered
		if len(policy.Order) > 0 {
			rank := make(map[string]int, len(policy.Order))
			for i, id := range policy.Order {
				rank[id] = i
			}
			// Stable insertion by policy rank; unlisted keep relative order after listed ones.
			for i := 1; i < len(ids); i++ {
				for j := i; j > 0; j-- {
					ri, rj := rankOr(ids[j], rank, len(policy.Order)), rankOr(ids[j-1], rank, len(policy.Order))
					if rj <= ri {
						break
					}
					ids[j], ids[j-1] = ids[j-1], ids[j]
				}
			}
		}
	}
	out := make([]ImageBackend, 0, len(ids))
	for _, id := range ids {
		if backend, ok := registry.Get(id); ok && backend.SupportsAccount(account) {
			out = append(out, backend)
		}
	}
	return out
}

func rankOr(id string, rank map[string]int, fallback int) int {
	if r, ok := rank[id]; ok {
		return r
	}
	return fallback
}

// IsKnownImageBackendID reports whether the id names a routable backend.
func IsKnownImageBackendID(id string) bool {
	switch id {
	case ImageBackendOpenAIAPI, ImageBackendOpenAICodexDirect, ImageBackendOpenAIResponses,
		ImageBackendExcelBPS, ImageBackendChatGPTWeb:
		return true
	default:
		return false
	}
}

// ValidateImageBackendPolicy rejects unknown keys and backend ids before a
// group stores them. parseImageBackendPolicy ignores anything it does not
// recognise, so without this a typo is invisible: the group keeps the
// default routing and nothing reports why.
func ValidateImageBackendPolicy(raw map[string][]string) error {
	for key, ids := range raw {
		if key != "order" && key != "disabled" {
			return fmt.Errorf("image_backend_policy: unknown key %q, expected \"order\" or \"disabled\"", key)
		}
		for _, id := range ids {
			if !IsKnownImageBackendID(id) {
				return fmt.Errorf("image_backend_policy: unknown backend %q in %q", id, key)
			}
		}
	}
	return nil
}

func policyContains(ids []string, target string) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

// forwardImagesViaRouter tries each candidate backend for the account.
// Only an explicit fallback moves to the next candidate; real upstream
// errors return to the handler's account-switch loop untouched.
func (s *OpenAIGatewayService) forwardImagesViaRouter(ctx context.Context, c *gin.Context, account *Account, body []byte, parsed *OpenAIImagesRequest, channelMappedModel string, fields ChannelUsageFields) (*OpenAIForwardResult, error) {
	var policy *ImageBackendPolicy
	var groupID int64
	if apiKey := getAPIKeyFromContext(c); apiKey != nil && apiKey.Group != nil {
		groupID = apiKey.Group.ID
		policy = parseImageBackendPolicy(apiKey.Group.ImageBackendPolicy)
	}
	candidates := s.imageBackendCandidates(account, parsed, policy)
	// Which backends the router resolved is the only way to tell a policy that
	// never arrived from one that ordered a backend out; log it once per request.
	slog.Info("image_backend_router_candidates",
		"account_id", account.ID,
		"group_id", groupID,
		"model", parsed.Model,
		"policy_order", policy.OrderOrNil(),
		"policy_disabled", policy.DisabledOrNil(),
		"candidates", imageBackendIDs(candidates),
	)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: account_type=%s", ErrNoImageBackendAvailable, account.Type)
	}
	input := &ImageGenerateInput{Account: account, Body: body, Parsed: parsed, MappedModel: channelMappedModel, Fields: fields}
	for _, backend := range candidates {
		SetOpsImageBackend(c, backend.ID())
		// Name the backend on the context so an upstream error handler
		// deeper in the chain punishes this backend, not the account's
		// image capability as a whole (stage-1 §1.2).
		result, err := backend.Generate(WithImageBackendID(ctx, backend.ID()), c, input)
		if errors.Is(err, ErrImageBackendFallback) {
			continue
		}
		return result, err
	}
	return nil, fmt.Errorf("%w: account_type=%s", ErrNoImageBackendAvailable, account.Type)
}

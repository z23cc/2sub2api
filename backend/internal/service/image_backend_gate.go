package service

import "context"

// imageBackendGate answers one question for the router phase: has this
// account run out of *every* image backend this group would route it to?
//
// It replaces two backend-blind checks. The legacy account-level
// openai:image_generation cooldown vetoed all backends at once, and
// imageQuotaBlocksAccount only ever read the codex window. Both predate
// a group being able to order a different backend first.
//
// The gate is built once per image request, where the group policy and the
// parsed request are both in hand, and travels on the context so the
// scheduler, the quota filter and turn admission all reach the same
// verdict. It is only ever built while the image backend router is
// enabled; with the router off no gate exists and the legacy checks stay
// in charge, so that path behaves exactly as before.
type imageBackendGate struct {
	service *OpenAIGatewayService
	policy  *ImageBackendPolicy
	parsed  *OpenAIImagesRequest
}

type imageBackendGateContextKey struct{}

// WithImageBackendGate puts the group's image routing decision on the
// context for the rest of the request. It returns ctx untouched when the
// router is disabled, which is what keeps router-off behaviour identical.
func (s *OpenAIGatewayService) WithImageBackendGate(ctx context.Context, group *Group, parsed *OpenAIImagesRequest) context.Context {
	if s == nil || ctx == nil || !s.imageBackendRouterEnabled(ctx) {
		return ctx
	}
	var policy *ImageBackendPolicy
	if group != nil {
		policy = parseImageBackendPolicy(group.ImageBackendPolicy)
	}
	return context.WithValue(ctx, imageBackendGateContextKey{}, &imageBackendGate{
		service: s, policy: policy, parsed: parsed,
	})
}

func imageBackendGateFromContext(ctx context.Context) *imageBackendGate {
	if ctx == nil {
		return nil
	}
	gate, _ := ctx.Value(imageBackendGateContextKey{}).(*imageBackendGate)
	return gate
}

// candidateIDs resolves the backends this account could serve the request
// on. Account selection runs before a request is necessarily parsed, so a
// missing parsed request falls back to the routing model alone; that only
// affects ExcelBPS eligibility, and erring towards including a backend
// errs towards scheduling the account, never towards blocking it.
func (g *imageBackendGate) candidateIDs(account *Account, requestedModel string) []string {
	if g == nil || g.service == nil || account == nil {
		return nil
	}
	parsed := g.parsed
	if parsed == nil {
		parsed = &OpenAIImagesRequest{Model: requestedModel}
	}
	return imageBackendIDs(g.service.imageBackendCandidates(account, parsed, g.policy))
}

// servesIgnoringAccountModelMapping reports whether one of the candidate
// backends serves this request without ever consulting the account's model
// mapping, which makes that mapping the wrong thing to filter the account on.
//
// An OAuth account's model_mapping lists what its Codex upstream serves.
// chatgpt_web does not go there: it drives the web interface and supplies the
// slug itself (chatgptWebImageModelSlugs), so a mapping without the image model
// says nothing about whether the account can draw. Letting it veto grounded 46
// of group 3's 110 accounts in production — every one of them provisioned from
// the same template, all usable through this backend.
//
// Only models this backend has an explicit slug for qualify; for anything else
// the mapping is still the honest signal.
func (g *imageBackendGate) servesIgnoringAccountModelMapping(account *Account, requestedModel string) bool {
	if g == nil || !chatgptWebServesImageModel(requestedModel) {
		return false
	}
	for _, id := range g.candidateIDs(account, requestedModel) {
		if id == ImageBackendChatGPTWeb {
			return true
		}
	}
	return false
}

// imageBackendIgnoresAccountModelMapping reports whether the image backend this
// group would route the account to serves the model without reading the
// account's model mapping, which makes that mapping the wrong thing to filter
// the account on.
//
// The generic scheduler filters ask supportsOpenAIRequestModel, which is the
// right question for every other request and the wrong one here. Without a gate
// on the context — every non-image request, and every image request with the
// router off — this is false and those filters behave exactly as before.
func imageBackendIgnoresAccountModelMapping(ctx context.Context, account *Account, requestedModel string) bool {
	gate := imageBackendGateFromContext(ctx)
	return gate != nil && gate.servesIgnoringAccountModelMapping(account, requestedModel)
}

// allBackendsPaused reports whether every candidate backend's quota window
// is exhausted. Unknown remaining never blocks (design decision D4), so an
// account the gateway has learned nothing about stays schedulable.
//
// No candidates at all is not "paused": that means this group routes no
// image backend to this account, which the router reports on its own.
func (g *imageBackendGate) allBackendsPaused(ctx context.Context, account *Account, requestedModel string) bool {
	if g == nil || g.service == nil || g.service.imageQuotaRepo == nil || account == nil {
		return false
	}
	ids := g.candidateIDs(account, requestedModel)
	if len(ids) == 0 {
		return false
	}
	for _, id := range ids {
		quotaKind := imageQuotaKindForBackend(id)
		if quotaKind == "" {
			return false
		}
		// Through the memoized read: candidate filtering runs per pool
		// account per request, so this must not be a query per account.
		if !g.service.imageQuotaWindowBlocked(ctx, account.ID, id, quotaKind) {
			// One usable backend is enough to keep the account schedulable.
			return false
		}
	}
	return true
}

import { describe, expect, it } from "vitest";
import {
  defaultImageBackendOrder,
  imageBackendOrderToPolicy,
  imageBackendPolicyToFormState,
  imageBackendRows,
  moveImageBackend,
  toggleImageBackend,
} from "../groupsImageBackendPolicy";

describe("imageBackendPolicyToFormState", () => {
  it("treats a missing or empty policy as the default routing", () => {
    for (const policy of [null, undefined, {}, { order: [], disabled: [] }]) {
      expect(imageBackendPolicyToFormState(policy)).toEqual({
        enabled: false,
        order: ["excel_bps", "openai_codex_direct", "openai_api"],
      });
    }
  });

  it("keeps the stored order first and appends backends the router would still try", () => {
    expect(
      imageBackendPolicyToFormState({
        order: ["chatgpt_web", "openai_codex_direct"],
        disabled: ["excel_bps"],
      }),
    ).toEqual({
      enabled: true,
      order: ["chatgpt_web", "openai_codex_direct", "openai_api"],
    });
  });

  it("leaves chatgpt_web unchecked unless the policy orders it", () => {
    expect(
      imageBackendPolicyToFormState({ disabled: ["openai_codex_direct"] }).order,
    ).toEqual(["excel_bps", "openai_api"]);
  });

  it("lets disabled win over order and drops ids the UI does not list", () => {
    expect(
      imageBackendPolicyToFormState({
        order: ["openai_responses", "chatgpt_web", "openai_codex_direct", "chatgpt_web"],
        disabled: ["openai_codex_direct", "openai_api"],
      }).order,
    ).toEqual(["chatgpt_web", "excel_bps"]);
  });
});

describe("imageBackendOrderToPolicy", () => {
  it("puts every unchecked backend into disabled", () => {
    expect(
      imageBackendOrderToPolicy(["chatgpt_web", "openai_api"]),
    ).toEqual({
      order: ["chatgpt_web", "openai_api"],
      disabled: ["openai_codex_direct", "excel_bps"],
    });
  });

  it("round-trips the default order to a policy that routes like no policy", () => {
    expect(imageBackendOrderToPolicy(defaultImageBackendOrder())).toEqual({
      order: ["excel_bps", "openai_codex_direct", "openai_api"],
      disabled: ["chatgpt_web"],
    });
  });
});

describe("imageBackendRows", () => {
  it("lists checked backends in order, then the rest", () => {
    expect(imageBackendRows(["openai_api", "chatgpt_web"])).toEqual([
      { id: "openai_api", enabled: true, index: 0 },
      { id: "chatgpt_web", enabled: true, index: 1 },
      { id: "openai_codex_direct", enabled: false, index: -1 },
      { id: "excel_bps", enabled: false, index: -1 },
    ]);
  });
});

describe("toggleImageBackend / moveImageBackend", () => {
  it("appends a newly checked backend and removes an unchecked one", () => {
    const order = ["openai_codex_direct"];
    toggleImageBackend(order, "chatgpt_web");
    expect(order).toEqual(["openai_codex_direct", "chatgpt_web"]);
    toggleImageBackend(order, "openai_codex_direct");
    expect(order).toEqual(["chatgpt_web"]);
  });

  it("swaps with the neighbour and ignores moves past either end", () => {
    const order = ["excel_bps", "openai_codex_direct", "chatgpt_web"];
    moveImageBackend(order, 2, -1);
    expect(order).toEqual(["excel_bps", "chatgpt_web", "openai_codex_direct"]);
    moveImageBackend(order, 0, -1);
    moveImageBackend(order, 2, 1);
    expect(order).toEqual(["excel_bps", "chatgpt_web", "openai_codex_direct"]);
  });
});

import type { ImageBackendPolicy } from "@/types";

// 管理端可配置的出图后端。openai_responses 后端认但路由不产生，不列出。
export const IMAGE_BACKEND_POLICY_IDS = [
  "openai_codex_direct",
  "chatgpt_web",
  "excel_bps",
  "openai_api",
] as const;

export type ImageBackendPolicyID = (typeof IMAGE_BACKEND_POLICY_IDS)[number];

export const IMAGE_BACKEND_ACCOUNT_TYPE: Record<
  ImageBackendPolicyID,
  "oauth" | "apikey"
> = {
  openai_codex_direct: "oauth",
  chatgpt_web: "oauth",
  excel_bps: "oauth",
  openai_api: "apikey",
};

// 未配置策略时路由实际走的后端与先后（OAuth：ExcelBPS 先于 codex；API Key：openai_api）。
// chatgpt_web 是 opt-in，不在默认集合里。
const DEFAULT_IMAGE_BACKEND_ORDER: readonly ImageBackendPolicyID[] = [
  "excel_bps",
  "openai_codex_direct",
  "openai_api",
];

export const defaultImageBackendOrder = (): string[] => [
  ...DEFAULT_IMAGE_BACKEND_ORDER,
];

const isListedBackend = (id: string): id is ImageBackendPolicyID =>
  (IMAGE_BACKEND_POLICY_IDS as readonly string[]).includes(id);

// 把已存策略还原成「启用顺序」：与路由行为一致——disabled 优先于 order；
// 未写进 order 也未禁用的默认后端仍会被尝试（排在 order 之后），所以视为已勾选并追加在后。
export function imageBackendPolicyToFormState(
  policy: ImageBackendPolicy | null | undefined,
): { enabled: boolean; order: string[] } {
  const storedOrder = policy?.order ?? [];
  const disabled = new Set(policy?.disabled ?? []);
  if (storedOrder.length === 0 && disabled.size === 0) {
    return { enabled: false, order: defaultImageBackendOrder() };
  }
  const order: string[] = [];
  for (const id of storedOrder) {
    if (isListedBackend(id) && !disabled.has(id) && !order.includes(id)) {
      order.push(id);
    }
  }
  for (const id of DEFAULT_IMAGE_BACKEND_ORDER) {
    if (!disabled.has(id) && !order.includes(id)) {
      order.push(id);
    }
  }
  return { enabled: true, order };
}

// 勾选的进 order（保持顺序），其余全部进 disabled。
export function imageBackendOrderToPolicy(
  order: string[],
): Required<ImageBackendPolicy> {
  return {
    order: [...order],
    disabled: IMAGE_BACKEND_POLICY_IDS.filter((id) => !order.includes(id)),
  };
}

export interface ImageBackendRow {
  id: ImageBackendPolicyID;
  enabled: boolean;
  // 在 order 中的位置；未启用为 -1
  index: number;
}

// 启用的按顺序在前，未启用的按目录顺序在后。
export function imageBackendRows(order: string[]): ImageBackendRow[] {
  const enabledRows = order
    .filter(isListedBackend)
    .map((id, index) => ({ id, enabled: true, index }));
  const disabledRows = IMAGE_BACKEND_POLICY_IDS.filter(
    (id) => !order.includes(id),
  ).map((id) => ({ id, enabled: false, index: -1 }));
  return [...enabledRows, ...disabledRows];
}

export function toggleImageBackend(order: string[], id: string): void {
  const idx = order.indexOf(id);
  if (idx === -1) {
    order.push(id);
  } else {
    order.splice(idx, 1);
  }
}

export function moveImageBackend(
  order: string[],
  index: number,
  delta: -1 | 1,
): void {
  const target = index + delta;
  if (index < 0 || target < 0 || target >= order.length) return;
  const [id] = order.splice(index, 1);
  order.splice(target, 0, id);
}

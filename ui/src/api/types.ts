// 与 docs/API.md 一一对应；字段蛇形命名

export type Tier = 'low' | 'mid' | 'high' | 'top';
export type Lane = 'claude_sub' | 'codex_sub' | 'agy_sub' | 'api' | 'media';
export type Kind = 'text' | 'image' | 'video' | 'animation';
export type Effort = '' | 'none' | 'low' | 'medium' | 'high' | 'xhigh' | 'max';
export type Mode = 'save' | 'balanced' | 'quality';
export type ThemeId = 'standard' | 'dianjiang' | 'academy' | 'harem' | 'seaking';
export type MediaTier = 'cheap' | 'default' | 'best' | 'free';
export type Source = 'mcp' | 'facade' | 'cli' | 'quick' | 'redo';

export interface Candidate { lane: Lane; provider?: string; model: string; display?: string; est_cost_usd?: number; skipped?: string }

export interface Call {
  id: string; ts: string; source: Source; host?: string; session_id?: string;
  kind: Kind; task_type: string; tier: Tier | null; media_tier?: MediaTier;
  lane: Lane; provider: string; model: string;
  reason: string[]; candidates: Candidate[]; fallback_from?: string;
  input_tokens?: number; output_tokens?: number; cache_read_tokens?: number;
  units?: number; unit?: 'image' | 'second';
  cost_usd: number; cost_native?: number; currency?: 'USD' | 'CNY';
  quota_units?: number; baseline_cost_usd: number; host_model?: string; baseline_model?: string; baseline_display?: string; baseline_unpriced?: boolean; baseline_price?: Price; baseline_per_unit_usd?: number;
  user_escalated: boolean; latency_ms: number; ok: boolean; error?: string;
  prompt_excerpt?: string; result_path?: string; job_id?: string;
  task_name?: string; model_display?: string;
  /** 只在接口输出：模型要应用去跑的工具个数；谁都装不下、退回应用压缩 */
  tool_calls?: number; too_long?: boolean;
}

export interface Decision {
  task_type: string; task_name?: string; tier_label?: string; tier: Tier | null; media_tier?: MediaTier; kind: Kind;
  candidates: Candidate[]; reason: string[]; sticky?: boolean;
  /** 智能分派的明细：note 非空表示没请 Jev（没打开、没密钥、沿用上次…） */
  smart?: { options?: SmartOption[]; note?: string };
  latency_ms?: number;
}
export interface SmartOption { model: string; display: string; tier?: Tier; lane: string; provider: string; prob: number; weight: number; score: number; rank?: number }
export interface LayaStatus { installed: boolean; downloaded: boolean; running: boolean; busy?: 'installing' | 'downloading' | 'starting'; progress?: number; device?: string; error?: string; disk_mb: number }
export interface JudgeModel { account: string; account_label: string; provider: string; model: string; display: string; tier: Tier }
export type Judge = 'laya' | 'jev' | 'model';
export interface SmartSettings { enabled: boolean; has_key: boolean; key_tail: string; judge: Judge; judge_account?: string; judge_model?: string; judge_models: JudgeModel[]; laya?: LayaStatus }

export type JobStatus = 'queued' | 'submitted' | 'running' | 'done' | 'failed' | 'canceled' | 'timeout';
export interface Job {
  id: string; kind: 'video' | 'animation'; status: JobStatus; progress: number; eta_seconds?: number;
  provider: string; model: string; prompt_excerpt: string; result_path?: string; error?: string; cost_usd?: number;
  cost_native?: number; currency?: 'USD' | 'CNY'; seconds?: number; created_at: string; updated_at: string; call_id: string;
  retry_options?: { lane: Lane; model: string; est_cost_usd: number }[]; code_dir?: string;
  // 动画详情页用
  title?: string; render_rounds?: number; render_note?: string; size?: string; fps?: number; lane?: Lane;
}

export type AccountStatus = 'ok' | 'warn' | 'missing' | 'error' | 'cooldown' | 'disabled';
export interface Account {
  id: string; kind: 'subscription' | 'api'; provider: string; icon?: string; label: string; base_url?: string; status: AccountStatus; detail: string;
  /** 本机登录的客户端（WinWork）：自动出现，不计费，和订阅排在一起 */
  local?: boolean;
  month_cost_usd?: number; month_cost_native?: number; currency?: string;
  quota?: { window: string; label?: string; pct: number; resets_at?: string; estimated?: boolean }[];
  plan?: string; plan_options?: string[]; plan_manual?: boolean; free_models?: string[]; allow_paid?: boolean; media_choice?: Record<string, string>; media_options?: Record<string, string[]>;
  tiers?: Record<string, string>; tier_options?: Record<string, string[]>; labels?: Record<string, string>; media?: { kind: 'image' | 'video'; model: string; display: string; free?: boolean }[]; models: string[]; needs_proxy?: boolean; enabled: boolean; install_hint?: string;
  top_up_url?: string;
  effort?: Effort; effort_ok?: boolean; // 思考强度；空表示服务默认
}

export interface Status {
  version: string; uptime_s: number; mode: Mode; theme: ThemeId; paused: boolean; projection: boolean;
  node_available: boolean; data_dir: string; currency?: 'USD' | 'CNY'; usd_per_cny?: number;
  /** 后台程序文件的指纹；busy 是重启会打断的请求与媒体任务数 */
  build?: string; busy?: number;
}

export interface UpdateInfo { current: string; latest: string; has_update: boolean; url: string; page: string; notes?: string; published_at: string; checked_at: string }

export interface Quota { account_id: string; label: string; provider?: string; window: string; pct: number; resets_at?: string; sub?: boolean; sub_label?: string; estimated?: boolean; observed_at?: string }

export interface Overview {
  calls: number; calls_delta_pct?: number; api_cost_usd: number; baseline_cost_usd: number; saved_usd: number; saved_pct: number; baseline_unpriced?: number;
  escalation_rate: number; escalation_hot_task?: string;
  tier_dist: { low: number; mid: number; high: number; top: number; media: number };
  lane_dist: { sub: number; api: number; media: number };
  daily: { date: string; cost_usd: number; baseline_cost_usd: number; calls: number }[];
  quotas: Quota[]; budget: { month_usd: number; limit_usd: number };
  top_tasks: { task_type: string; name?: string; lane: 'sub' | 'api' | 'media'; metric: string }[];
}

export interface TaskRule { task_type: string; name?: string; kind?: string; media_tier?: MediaTier; how: string; tier: Tier; lanes: ('sub' | 'api')[]; count_7d: number; suggest?: Tier; builtin?: boolean; disabled?: boolean }
export interface ExplicitRule { id: string; triggers: string[]; effect: string; tier?: Tier; builtin: boolean; enabled: boolean }
export interface ContextRule { id: string; title: string; off_effect: string; enabled: boolean }
/** 档位候选表里的一条；on 是现在生效的，note 是跳过原因（未接入、冷却中） */
export interface TierPick { id: string; lane: Lane; account_id?: string; model: string; name: string; group: string; icon?: string; on: boolean; note?: string }
/** 一档的候选：生效的按顺序在前，其余可选的跟在后面；custom 为假时跟着内置排法走 */
export interface TierTable { custom: boolean; picks: TierPick[]; inherited?: string[] }
export type PickTier = 'low' | 'mid' | 'high';
export type PickKey = PickTier | 'image' | 'video';
/** 一个宿主三档加生图、生视频的候选表 */
export type HostTiers = Record<PickTier, TierTable> & Partial<Record<'image' | 'video', TierTable>>;
export interface Rules {
  task_table: TaskRule[]; explicit: ExplicitRule[]; context_rules: ContextRule[]; classifier?: Record<string, unknown>;
  tiers?: Record<'low' | 'mid' | 'high', TierTable>;
  /** 出图、出视频的先后表；保存时用 media_picks */
  media_order?: Record<'image' | 'video', TierTable>;
  media_picks?: Partial<Record<'image' | 'video', string[]>>;
  /** 保存时用：档位 → 候选标识，按顺序；空数组回到内置排法 */
  tier_picks?: Partial<Record<'low' | 'mid' | 'high', string[]>>;
}
export interface Suggestion { task_type: string; name?: string; escalations: number; from_tier: Tier; to_tier: Tier; weekly_delta_usd: number }

export type IntegrationId = string;
export interface Integration {
  id: IntegrationId; name?: string; custom?: boolean; disabled?: boolean; status: 'connected' | 'disconnected' | 'manual';
  options: { write_claude_md?: boolean; opusplan?: boolean; commands?: boolean; takeover?: boolean; disabled?: boolean }; snippet?: string; available?: boolean; detail?: string;
  calls_7d?: number; last_call?: string;
  /** 写进宿主菜单的型号数；只有带型号表的宿主有 */
  models_count?: number;
  /** 这个宿主自己排过几项候选表（三档 + 生图/生视频） */
  tiers_custom?: number;
  /** 应用原价按哪个型号、什么单价算；source 是 custom（手填）、builtin（内置价目表）或 none（没有价） */
  baseline?: AppBaseline;
}

export interface Price { input_per_m: number; output_per_m: number; cache_read_per_m?: number; currency?: 'USD' | 'CNY' }
export interface AppBaseline { model: string; display: string; default_model: string; default_display: string; price?: Price; source: 'custom' | 'builtin' | 'none'; recomputed?: number }

/** 宿主型号表里的一个候选；on 是现在写进宿主的，default 是跟着默认走时会选上的 */
export interface HostModel { id: string; name: string; group: string; icon?: string; on: boolean; default?: boolean }
/** 选中的按顺序排前面，其余候选跟在后面；custom 为假时新账号的型号会自动加进来 */
export interface HostModelList { models: HostModel[]; custom: boolean }
/** Claude Code 菜单里的一个固定位置（opus、sonnet、haiku、fable、custom）接管时填的型号 */
export interface ClaudeSlot { key: string; label: string; use: string; model: string; default: string; name: string }
export interface ClaudeSlotList { slots: ClaudeSlot[]; choices: HostModel[] }

export interface Settings {
  monthly_api_limit_usd: number; subscription_yield_pct: number; default_mode: Mode; theme: ThemeId;
  hotkey: string; proxy: string; save_prompts: boolean; launch_at_login: boolean; data_dir: string; facade_key: string;
  auto_evaluate_monthly: boolean; rules_only: boolean; lab_notch?: boolean; tray_icon?: TrayIcon; currency: 'USD' | 'CNY'; usd_per_cny: number; notifications: { quota: boolean; budget: boolean; media: boolean; suggestions: boolean };
}

export interface Theme { id: ThemeId; name: string; words: Record<string, string> }
/** 菜单栏图标样式，和 internal/config 的 TrayIcons 一致 */
export type TrayIcon = 'tile' | 'frame' | 'fork' | 'patchbay' | 'lever' | 'breakout' | 'pixel' | 'ladder';

export interface Evaluation {
  id: string; status: 'running' | 'done' | 'failed'; started_at: string; finished_at?: string; sample: number; cost_usd: number;
  range_label?: string;
  summary: { low_better: number; tie: number; high_better: number };
  error?: string; note?: string;
  by_task: { task_type: string; name?: string; n: number; low_better: number; tie: number; high_better: number; suggestion?: string; to_tier?: Tier; weekly_delta_usd?: number }[];
}

export interface QuickPreview extends Decision { alternatives: { label: string; lane: Lane; provider: string; model: string; display?: string; est_cost_usd?: number; note?: string; tier?: Tier; media_tier?: MediaTier }[] }

export interface Onboarding { done: boolean; steps: { cli_detected: boolean; api_added: boolean; claude_connected: boolean; tried: boolean } }

export interface MediaLibrary { jobs: Job[]; items: Call[] }

export type QuickEvent =
  | { type: 'text_delta'; text: string }
  | { type: 'media'; path: string; kind: Kind }
  | { type: 'job'; job: Job }
  | { type: 'done'; call: Call }
  | { type: 'error'; message: string };

/** 一次请求开始交给某个渠道；换候选时用同一个 id 再发一次（attempt 加一）。model 往后是学院页用的 */
export interface CallStart {
  id: string; host?: string; lane: Lane; provider: string;
  model?: string; display?: string; kind?: Kind; tier?: Tier; rule_tier?: Tier; judge?: string;
  task_type?: string; task_name?: string; session_id?: string; stream?: boolean; tool_turn?: boolean; sticky?: boolean; attempt?: number; est_tokens?: number;
}
/** 兼容入口谁都装不下，原样退回应用 */
export interface Bounce { host?: string; session_id?: string; est_tokens: number; max_tokens?: number }

export type StreamEvent =
  | { type: 'quota'; data: { quotas: Quota[] } }
  | { type: 'job'; data: { job: Job } }
  | { type: 'call'; data: { call: Call } }
  | { type: 'call_start'; data: CallStart }
  | { type: 'bounce'; data: Bounce }
  | { type: 'notice'; data: { title: string; body: string; level?: 'info' | 'warn' | 'error' } }
  | { type: 'status'; data: Status };

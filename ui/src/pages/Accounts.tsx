import { useEffect, useState } from 'react';
import { api, ApiError, subscribeEvents } from '../api/client';
import type { Account, Effort, Tier } from '../api/types';
import { Bar, Dot, ErrorLine, Modal, toast } from '../components/ui';
import { MediaSprite, TierSprite } from '../components/Pixel';
import { accountIcon, ICON_CHOICES, vendorSrc, VendorLogo } from '../components/Vendor';
import { accountCost } from '../format';
import { errText, useLoad } from '../hooks';
import { useTheme } from '../theme/ThemeContext';
import { desktop } from '../tauri';

const API_PROVIDERS = [
  { id: 'zhipu', label: '智谱', url: 'https://open.bigmodel.cn' },
  { id: 'dashscope', label: '百炼', url: 'https://bailian.console.aliyun.com' },
  { id: 'deepseek', label: 'DeepSeek', url: 'https://platform.deepseek.com' },
  { id: 'ark', label: '火山方舟', url: 'https://console.volcengine.com/ark' },
  { id: 'agnes', label: 'Agnes AI', url: 'https://www.agnes-ai.cn' },
  { id: 'moonshot', label: 'Moonshot', url: 'https://platform.moonshot.cn' },
  { id: 'minimax', label: 'MiniMax', url: 'https://platform.minimaxi.com' },
  { id: 'openrouter', label: 'OpenRouter', url: 'https://openrouter.ai' },
  { id: 'custom', label: '自定义服务', url: '' }, // 任何 OpenAI 兼容地址，型号从服务拉
];

const EFFORTS: { id: Effort; label: string }[] = [
  { id: '', label: '默认' },
  { id: 'none', label: '关闭' },
  { id: 'low', label: '轻度' },
  { id: 'medium', label: '中度' },
  { id: 'high', label: '深度' },
  { id: 'xhigh', label: '极深' },
  { id: 'max', label: '最高' },
];
const effortLabel = (e?: Effort) => (EFFORTS.find((x) => x.id === (e ?? '')) ?? EFFORTS[0]).label;

const STATUS: Record<Account['status'], { dot: 'ok' | 'warn' | 'no' | 'err'; text: (a: Account) => string }> = {
  ok: { dot: 'ok', text: () => '可用' },
  warn: { dot: 'warn', text: (a) => (a.local ? '没打开' : `额度 ${a.quota?.[0]?.pct ?? ''}%`) },
  missing: { dot: 'no', text: () => '未连接' },
  error: { dot: 'err', text: (a) => (/余额/.test(a.detail) || a.top_up_url ? '余额不足' : '出错') },
  cooldown: { dot: 'warn', text: () => '额度暂时用完' },
  disabled: { dot: 'no', text: () => '已停用' },
};

export function Accounts() {
  const { t } = useTheme();
  const { data, setData, error, reload } = useLoad(() => api.accounts());
  const [adding, setAdding] = useState(false);
  const [err, setErr] = useState<ApiError | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [tierEdit, setTierEdit] = useState<Account | null>(null);
  const [iconEdit, setIconEdit] = useState<Account | null>(null);
  const [keyEdit, setKeyEdit] = useState<Account | null>(null);
  // 订阅额度：点「刷新」让后台去官方命令里问一次，回来的 quota 事件触发重载
  const [refreshing, setRefreshing] = useState(false);
  useEffect(() => subscribeEvents((e) => { if (e.type === 'quota') { setRefreshing(false); void reload(); } }), [reload]);
  const refreshQuota = async () => { setRefreshing(true); try { await api.refreshQuota(); } catch { setRefreshing(false); } setTimeout(() => setRefreshing(false), 120000); };
  // 本机登录的客户端（WinWork）自动出现、不计费，和订阅排在一起；停用的沉到各组最后，其余保持原顺序
  const enabledFirst = (list: Account[]) => [...list].sort((x, y) => Number(!x.enabled) - Number(!y.enabled));
  const subs = enabledFirst(data?.filter((a) => a.kind === 'subscription' || a.local) ?? []);
  const apis = enabledFirst(data?.filter((a) => a.kind === 'api' && !a.local) ?? []);

  const act = async (id: string, fn: () => Promise<unknown>) => {
    setBusy(id); setErr(null);
    try { await fn(); await reload(); } catch (e) { setErr(e as ApiError); } finally { setBusy(null); }
  };
  const monthCost = (a: Account) => accountCost(a);
  const ORDER = ['top', 'high', 'mid', 'low'];
  const name = (a: Account, m: string) => (m ? a.labels?.[m] ?? m : '不用');
  const isFree = (a: Account, m: string) => !!m && (a.free_models ?? []).includes(m);
  const sortedTiers = (a: Account) => Object.entries(a.tiers ?? {}).sort(([x], [y]) => ORDER.indexOf(x) - ORDER.indexOf(y));
  const isTier = (k: string): k is Tier => ['low', 'mid', 'high', 'top'].includes(k);
  /** 档位一行瓦片，不做成按钮；点任意一块进编辑 */
  const tierTiles = (a: Account) => (
    <div className="tiles" role="button" tabIndex={0} title="点一下改各档位用谁" onClick={() => setTierEdit(a)} onKeyDown={(e) => { if (e.key === 'Enter') setTierEdit(a); }}>
      {sortedTiers(a).map(([k, v]) => (
        <span key={k} className={`tile ${v ? '' : 'off'}`}>{isTier(k) && <TierSprite tier={k} scale={2} />}<span className="tn">{isTier(k) ? t(`tier.${k}`) : k}</span><span className="tm">{name(a, v)}</span>{isFree(a, v) && <span className="free">免费</span>}</span>
      ))}
      {a.media_choice
        ? (['image', 'video'] as const).filter((k) => a.media_options?.[k]?.length).map((k) => {
            const chosen = a.media_choice?.[k] ?? '';
            return <span key={k} className={`tile media ${chosen ? '' : 'off'}`} title={chosen}><MediaSprite kind={k} scale={2} /><span className="chip c-m">{t(k === 'video' ? 'media.video' : 'media.image')}</span><span className="tm">{name(a, chosen)}</span>{isFree(a, chosen) && <span className="free">免费</span>}</span>;
          })
        : (a.media ?? []).map((m) => (
          <span key={m.model} className="tile media" title={m.model}><MediaSprite kind={m.kind} scale={2} /><span className="chip c-m">{t(m.kind === 'video' ? 'media.video' : 'media.image')}</span><span className="tm">{m.display}</span>{m.free && <span className="free">免费</span>}</span>
        ))}
      {a.effort && <span className="tile"><span className="tn">思考</span><span className="tm">{effortLabel(a.effort)}</span></span>}
      <span className="chev">▾</span>
    </div>
  );

  return (
    <>
      <div className="ct" data-tauri-drag-region>
        <h4 data-tauri-drag-region>{t('nav.accounts')}</h4>
        <div className="tools">
          <button className="btn" disabled={busy === 'detect'} onClick={() => act('detect', () => api.detectAccounts())}>{busy === 'detect' ? '正在检测…' : '重新检测本机命令'}</button>
          <button className="btn" onClick={() => setAdding(true)}>＋ 添加按量付费账号</button>
        </div>
      </div>
      {(error || err) && <ErrorLine {...errText(error ?? err)!} />}
      {data && (
        <>
          <div className="row mb6"><span className="hint">订阅</span><span className="grow" /><button className="btn sm" disabled={refreshing} onClick={refreshQuota}>{refreshing ? '正在刷新…' : '刷新额度'}</button></div>
          {subs.map((a) => (
            <div key={a.id} className={`acct ${a.enabled ? '' : 'dim'}`}>
              <VendorLogo provider={accountIcon(a)} />
              <div className="grow"><b>{a.label}</b>{a.plan && <span className="plan">{a.plan}</span>}<div className="hint">{a.detail}</div></div>
              <span><Dot s={STATUS[a.status].dot} />{STATUS[a.status].text(a)}</span>
              {a.status === 'missing'
                ? <button className="btn sm" onClick={() => a.install_hint && toast(`在终端运行：${a.install_hint}`)}>怎么安装</button>
                : a.local
                  ? <button className="btn sm" disabled={busy === a.id} onClick={() => act(a.id, () => api.updateAccount(a.id, { enabled: !a.enabled }))}>{a.enabled ? '停用' : '启用'}</button>
                  : null}
              {((a.tiers && Object.keys(a.tiers).length > 0) || (a.media && a.media.length > 0)) && tierTiles(a)}
              {a.kind === 'subscription' && a.quota && a.quota.length > 0 && (
                <div className="quota-row">
                  {a.quota.map((q) => (
                    <span key={q.window} className="qw" title={q.resets_at ? `${new Date(q.resets_at).toLocaleString()} 重置` : undefined}>
                      <em>{q.label ?? q.window}{q.estimated && <span className="chip" title="按 Switchboard 的记录估的；没标的由官方命令回报">估算</span>}</em><Bar pct={q.pct} tone={q.pct >= 80 ? 'amber' : undefined} /><b>{Math.round(q.pct)}%</b>
                    </span>
                  ))}
                </div>
              )}
              {a.status === 'cooldown' && <span className="hint">{a.detail}</span>}
            </div>
          ))}
          <div className="hint">订阅只接不带工具的请求；带工具的智能体回合走按量付费</div>
          <div className="hint" style={{ margin: '14px 0 6px' }}>按量付费</div>
          {apis.length === 0 && <div className="hint mb12">还没有按量付费账号；杂活会先用订阅额度</div>}
          {apis.map((a) => (
            <div key={a.id} className={`acct ${a.enabled ? '' : 'dim'}`}>
              <VendorLogo provider={accountIcon(a)} />
              <div className="grow"><b>{a.label}</b>{a.plan && <span className="plan">{a.plan}</span>}<div className="hint">{a.detail}</div></div>
              <span><Dot s={STATUS[a.status].dot} />{STATUS[a.status].text(a)}</span>
              {a.status === 'error' && a.top_up_url
                ? <button className="btn sm" onClick={() => desktop.openUrl(a.top_up_url!)}>去充值</button>
                : a.status === 'error'
                  ? <button className="btn sm" disabled={busy === a.id} onClick={() => act(a.id, async () => { await api.verifyAccount(a.id); toast(`${a.label} 验证通过，密钥可用`); })}>重新验证</button>
                  : <span className="muted">{monthCost(a) && `本月 ${monthCost(a)}`}</span>}

              <select className="sel" value="" onChange={(e) => { const v = e.target.value; if (v === 'toggle') void act(a.id, () => api.updateAccount(a.id, { enabled: !a.enabled })); if (v === 'icon') setIconEdit(a); if (v === 'edit') setKeyEdit(a); if (v === 'verify') void act(a.id, async () => { await api.verifyAccount(a.id); toast(a.provider === 'custom' ? `${a.label} 型号已更新` : `${a.label} 验证通过，密钥可用`); }); if (v === 'delete') void act(a.id, () => api.deleteAccount(a.id)); }}>
                <option value="">操作 ▾</option><option value="edit">改密钥 / 地址</option><option value="verify">{a.provider === 'custom' ? '刷新型号' : '重新验证'}</option>{a.provider === 'custom' && <option value="icon">换图标</option>}<option value="toggle">{a.enabled ? '停用' : '启用'}</option><option value="delete">删除</option>
              </select>
              {((a.tiers && Object.keys(a.tiers).length > 0) || (a.media && a.media.length > 0)) && tierTiles(a)}
            </div>
          ))}
          <div className="hint mt12">密钥只存在这台电脑上，不会上传</div>
        </>
      )}
      {keyEdit && <EditAccount account={keyEdit} onClose={() => setKeyEdit(null)} onSaved={() => { setKeyEdit(null); void reload(); }} />}
      {iconEdit && (
        <Modal title={`${iconEdit.label} 的图标`} onClose={() => setIconEdit(null)} width={420}>
          <IconPicker value={iconEdit.icon ?? ''} onChange={(v) => { const id = iconEdit.id; setIconEdit(null); void act(id, () => api.updateAccount(id, { icon: v })); }} />
        </Modal>
      )}
      {adding && <AddAccount onClose={() => setAdding(false)} onAdded={(a) => { setData([...(data ?? []), a]); setAdding(false); }} />}
      {tierEdit && (
        <Modal title={`${tierEdit.label} · 各档位用谁`} onClose={() => setTierEdit(null)}>
          {Object.entries(tierEdit.tiers ?? {}).sort(([x], [y]) => ORDER.indexOf(x) - ORDER.indexOf(y)).map(([k, v]) => (
            <div key={k} className="setrow">
              <div className="tt">{isTier(k) ? <><TierSprite tier={k} scale={2} /> {t(`tier.${k}`)}</> : k}</div>
              <select className="sel" value={v} onChange={async (e) => { const tiers = { ...tierEdit.tiers, [k]: e.target.value }; setTierEdit({ ...tierEdit, tiers }); await act(tierEdit.id, () => api.updateAccount(tierEdit.id, { tiers })); }}>
                {tierEdit.kind === 'api' && <option value="">不用</option>}
                {[...(v ? [v] : []), ...(tierEdit.models ?? []).filter((m) => m !== v)].filter((m) => tierEdit.allow_paid !== false || isFree(tierEdit, m)).map((m) => <option key={m} value={m}>{name(tierEdit, m)}{isFree(tierEdit, m) ? '（免费）' : ''}</option>)}
              </select>
            </div>
          ))}
          {tierEdit.media_choice && (['image', 'video'] as const).filter((k) => tierEdit.media_options?.[k]?.length).map((k) => (
            <div key={k} className="setrow">
              <div className="tt"><MediaSprite kind={k} scale={2} /> {t(k === 'video' ? 'media.video' : 'media.image')}</div>
              <select className="sel" value={tierEdit.media_choice?.[k] ?? ''} onChange={async (e) => { const v = e.target.value; setTierEdit({ ...tierEdit, media_choice: { ...(tierEdit.media_choice ?? {}), [k]: v } }); await act(tierEdit.id, () => api.updateAccount(tierEdit.id, { media: { [k]: v } })); }}>
                <option value="">不用</option>
                {(tierEdit.media_options?.[k] ?? []).filter((m) => tierEdit.allow_paid !== false || isFree(tierEdit, m)).map((m) => <option key={m} value={m}>{name(tierEdit, m)}{isFree(tierEdit, m) ? '（免费）' : ''}</option>)}
              </select>
            </div>
          ))}
          {tierEdit.effort_ok && (
            <div className="setrow">
              <div className="tt">思考强度<div className="hint">调低更快更省，难题可能答得浅</div></div>
              <select className="sel" value={tierEdit.effort ?? ''} onChange={async (e) => { const effort = e.target.value as Effort; setTierEdit({ ...tierEdit, effort }); await act(tierEdit.id, () => api.updateAccount(tierEdit.id, { effort })); }}>
                {EFFORTS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
              </select>
            </div>
          )}
          {tierEdit.free_models && tierEdit.free_models.length > 0 && (
            <div className="setrow">
              <div className="tt">计费<div className="hint">只用免费时，收费型号从档位里摘掉；改回来要重新选</div></div>
              <select className="sel" value={tierEdit.allow_paid ? 'paid' : 'free'} onChange={async (e) => { const allow_paid = e.target.value === 'paid'; setTierEdit({ ...tierEdit, allow_paid }); await act(tierEdit.id, () => api.updateAccount(tierEdit.id, { allow_paid })); const fresh = (await api.accounts()).find((x) => x.id === tierEdit.id); if (fresh) setTierEdit(fresh); }}>
                <option value="free">只用免费型号</option>
                <option value="paid">免费和按量都用</option>
              </select>
            </div>
          )}
          {tierEdit.plan_manual && tierEdit.plan_options && (
            <div className="setrow">
              <div className="tt">套餐<div className="hint">命令行查不到，自己选一个挂在账号名旁</div></div>
              <select className="sel" value={tierEdit.plan ?? ''} onChange={async (e) => { const plan = e.target.value; setTierEdit({ ...tierEdit, plan }); await act(tierEdit.id, () => api.updateAccount(tierEdit.id, { plan })); }}>
                <option value="">不显示</option>
                {tierEdit.plan_options.map((o) => <option key={o} value={o}>{o}</option>)}
              </select>
            </div>
          )}
        </Modal>
      )}
    </>
  );
}

export function AddAccount({ onClose, onAdded, embedded, onSkip }: { onClose?: () => void; onAdded: (a: Account) => void; embedded?: boolean; onSkip?: () => void }) {
  const [provider, setProvider] = useState('zhipu');
  const [key, setKey] = useState('');
  const [baseUrl, setBaseUrl] = useState('');
  const [label, setLabel] = useState('');
  const [icon, setIcon] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<ApiError | null>(null);
  const p = API_PROVIDERS.find((x) => x.id === provider)!;
  const custom = provider === 'custom';
  const submit = async () => {
    if (!key.trim() || (custom && !baseUrl.trim())) return;
    setBusy(true); setErr(null);
    try { onAdded(await api.addAccount({ provider, api_key: key.trim(), base_url: baseUrl.trim() || undefined, label: label.trim() || undefined, icon: icon || undefined })); }
    catch (e) { setErr(e as ApiError); } finally { setBusy(false); }
  };
  const body = (
    <>
      <div className="onb-grid" style={{ display: 'grid', gridTemplateColumns: 'repeat(3, 1fr)', gap: 8, marginBottom: 12 }}>
        {API_PROVIDERS.slice(0, embedded ? 3 : API_PROVIDERS.length).map((x) => (
          <button key={x.id} className={`acct ${provider === x.id ? 'pick' : ''}`} style={{ margin: 0 }} onClick={() => setProvider(x.id)}><VendorLogo provider={x.id} /><b>{x.label}</b></button>
        ))}
      </div>
      {custom && <input className="input mb6" placeholder="接口地址，如 http://10.0.0.8:30880/v1" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} autoFocus />}
      <input className="input mb6" placeholder={custom ? '粘贴 API Key' : `粘贴${p.label} API Key`} value={key} onChange={(e) => setKey(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && submit()} autoFocus={!custom} />
      {custom && <input className="input mb6" placeholder="名称，留空用地址里的主机名" value={label} onChange={(e) => setLabel(e.target.value)} />}
      {custom && <IconPicker value={icon} onChange={setIcon} />}
      {provider === 'openrouter' && <input className="input mb6" placeholder="自定义地址，留空用官方" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} />}
      {err && <div className="hint err-text mb6">{err.message}</div>}
      {custom ? <div className="hint">型号从服务的型号列表里读；服务那边加了型号，点「刷新型号」</div> : <div className="hint">没有账号？<a href={p.url} onClick={(e) => { e.preventDefault(); void desktop.openUrl(p.url); }}>去{p.label}开放平台注册</a>{embedded && <>　也可以跳过，杂活会先用订阅额度</>}</div>}
    </>
  );
  if (embedded) {
    return (
      <>
        {body}
        <div className="nav" style={{ display: 'flex', justifyContent: 'flex-end', gap: 6, marginTop: 18 }}>
          {onSkip && <button className="btn" onClick={onSkip}>跳过</button>}
          <button className="btn pri" disabled={busy || !key.trim() || (custom && !baseUrl.trim())} onClick={submit}>{busy ? '正在验证…' : '验证并继续'}</button>
        </div>
      </>
    );
  }
  return (
    <Modal title="添加按量付费账号" onClose={onClose!} width={520}>
      {body}
      <div className="row mt12" style={{ justifyContent: 'flex-end' }}>
        <button className="btn" onClick={onClose}>取消</button>
        <button className="btn pri" disabled={busy || !key.trim() || (custom && !baseUrl.trim())} onClick={submit}>{busy ? '正在验证…' : '验证并添加'}</button>
      </div>
    </Modal>
  );
}

/** 改密钥、接口地址、名字：先验证再存，坏密钥不会覆盖旧的 */
function EditAccount({ account: a, onClose, onSaved }: { account: Account; onClose: () => void; onSaved: () => void }) {
  const [key, setKey] = useState('');
  const [baseUrl, setBaseUrl] = useState(a.base_url ?? '');
  const [label, setLabel] = useState(a.label);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<ApiError | null>(null);
  const editable = a.provider === 'custom' || a.provider === 'openrouter';
  const dirty = key.trim() !== '' || (editable && baseUrl.trim() !== (a.base_url ?? '')) || (a.provider === 'custom' && label.trim() !== a.label);
  const submit = async () => {
    setBusy(true); setErr(null);
    const patch: { api_key?: string; base_url?: string; label?: string } = {};
    if (key.trim()) patch.api_key = key.trim();
    if (editable && baseUrl.trim() !== (a.base_url ?? '')) patch.base_url = baseUrl.trim();
    if (a.provider === 'custom' && label.trim() !== a.label) patch.label = label.trim();
    try { await api.updateAccount(a.id, patch); toast('已验证并保存'); onSaved(); } catch (e) { setErr(e as ApiError); setBusy(false); }
  };
  return (
    <Modal title={`${a.label} · 改密钥 / 地址`} onClose={onClose} width={480}>
      {a.provider === 'custom' && <input className="input mb6" placeholder="名称" value={label} onChange={(e) => setLabel(e.target.value)} />}
      {editable && <input className="input mb6" placeholder="接口地址" value={baseUrl} onChange={(e) => setBaseUrl(e.target.value)} />}
      <input className="input mb6" type="password" placeholder="新密钥，留空不改" value={key} onChange={(e) => setKey(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && dirty && submit()} autoFocus />
      {err && <div className="hint err-text mb6">{err.message}</div>}
      <div className="hint">保存前用新值验证一次，没通过不动旧的</div>
      <div className="row mt12" style={{ justifyContent: 'flex-end' }}>
        <button className="btn" onClick={onClose}>取消</button>
        <button className="btn pri" disabled={busy || !dirty} onClick={submit}>{busy ? '正在验证…' : '验证并保存'}</button>
      </div>
    </Modal>
  );
}

/** 自定义服务的图标：「自动」按型号名认，也可以挑一个厂商的 */
function IconPicker({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  return (
    <div className="ipick mb6">
      <button className={value === '' ? 'on' : ''} onClick={() => onChange('')}>自动</button>
      {ICON_CHOICES.map((c) => (
        <button key={c.id} className={value === c.id ? 'on' : ''} title={c.label} onClick={() => onChange(c.id)}><img src={vendorSrc(c.id)} alt={c.label} /></button>
      ))}
    </div>
  );
}

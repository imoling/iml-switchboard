import { useEffect, useState } from 'react';
import { api, ApiError } from '../api/client';
import type { ClaudeSlotList, HostModel } from '../api/types';
import { errText } from '../hooks';
import { ErrorLine, Modal, toast } from './ui';

/** 按来源分组：Switchboard 的路由型号在前，账号的型号按账号名排 */
function groups(choices: HostModel[]) {
  const out: [string, HostModel[]][] = [];
  for (const c of choices) {
    const g = out.find(([name]) => name === c.group);
    if (g) g[1].push(c);
    else out.push([c.group, [c]]);
  }
  return out;
}

/** Claude Code 的 /model 菜单只有几个固定位置：每个位置填一个档位或账号里的型号 */
export function ClaudeSlotsDialog({ onClose }: { onClose: () => void }) {
  const [data, setData] = useState<ClaudeSlotList | null>(null);
  const [sel, setSel] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<ApiError | null>(null);

  const load = (d: ClaudeSlotList) => { setData(d); setSel(Object.fromEntries(d.slots.map((s) => [s.key, s.model]))); };
  useEffect(() => { api.claudeSlots().then(load).catch((e) => setErr(e as ApiError)); }, []);

  const dirty = !!data && data.slots.some((s) => sel[s.key] !== s.model);
  const changed = !!data && data.slots.some((s) => sel[s.key] !== s.default);
  const save = async (slots: Record<string, string>) => {
    setBusy(true); setErr(null);
    try {
      await api.setClaudeSlots(slots);
      toast('已保存，新开会话生效');
      onClose();
    } catch (e) { setErr(e as ApiError); setBusy(false); }
  };

  return (
    <Modal title="Claude Code 菜单里的型号" onClose={onClose} width={560}>
      {err && <ErrorLine {...errText(err)!} />}
      {!data && !err && <div className="hint">正在读取…</div>}
      {data && (
        <div className="hm-scroll">
          {data.slots.map((s) => (
            <div key={s.key} className="hm-row">
              <div className="grow">
                <b>{s.label}</b>
                <div className="hint">{s.use}</div>
              </div>
              <select className="sel" value={sel[s.key]} aria-label={s.label} onChange={(e) => setSel({ ...sel, [s.key]: e.target.value })}>
                {s.default === '' && <option value="">不加</option>}
                {groups(data.choices).map(([g, items]) => (
                  <optgroup key={g} label={g}>
                    {items.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                  </optgroup>
                ))}
              </select>
            </div>
          ))}
        </div>
      )}
      <div className="hm-foot">
        {changed && <button className="btn sm" disabled={busy} onClick={() => save({})}>回到默认</button>}
        <span className="grow" />
        <button className="btn sm" disabled={busy} onClick={onClose}>取消</button>
        <button className="btn pri sm" disabled={!dirty || busy} onClick={() => save(sel)}>{busy ? '正在保存…' : '保存'}</button>
      </div>
    </Modal>
  );
}

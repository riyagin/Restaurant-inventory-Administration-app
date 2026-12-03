import { useEffect, useState } from 'react';
import { getHRPolicies, saveHRPolicy } from '../../api';
import CurrencyInput from '../../components/CurrencyInput';
import { fmtIDR } from '../../format';

// Aturan Kebijakan — every HR business policy registered in code
// (server-go/internal/policy/catalog) with its state from the policy registry
// (migration 097): on/off, parameters, and how each rule is enforced. A new
// policy file shows up here on its own after the server restarts.

const MODES = [
  { value: 'enforce', label: 'Wajib', hint: 'Pelanggaran menolak pengajuan', color: '#c5221f', bg: '#fce8e6' },
  { value: 'warn', label: 'Peringatan', hint: 'Ditampilkan, pengajuan tetap diterima', color: '#8a5300', bg: '#fff4e5' },
  { value: 'off', label: 'Nonaktif', hint: 'Tidak diperiksa', color: '#556', bg: '#eef0f3' },
];
const MODE = Object.fromEntries(MODES.map(m => [m.value, m]));

const toDraft = (p) => ({
  enabled: p.enabled,
  params: Object.fromEntries(p.params.map(x => [x.key, x.value])),
  modes: Object.fromEntries(p.rules.map(r => [r.code, r.mode])),
});

const sameDraft = (a, b) => JSON.stringify(a) === JSON.stringify(b);

function fmtTime(t) {
  if (!t) return '';
  return new Date(t).toLocaleString('id-ID', { dateStyle: 'medium', timeStyle: 'short' });
}

function ModePicker({ value, onChange, disabled }) {
  return (
    <div role="radiogroup" style={{ display: 'inline-flex', border: '1px solid #d0d4dc', borderRadius: 8, overflow: 'hidden' }}>
      {MODES.map((m, i) => {
        const on = value === m.value;
        return (
          <button key={m.value} type="button" role="radio" aria-checked={on} title={m.hint} disabled={disabled}
            onClick={() => onChange(m.value)}
            style={{
              border: 'none', borderLeft: i ? '1px solid #d0d4dc' : 'none', padding: '0.3rem 0.7rem',
              fontSize: '0.8rem', cursor: disabled ? 'default' : 'pointer',
              background: on ? m.bg : 'transparent', color: on ? m.color : '#667', fontWeight: on ? 600 : 400,
            }}>
            {m.label}
          </button>
        );
      })}
    </div>
  );
}

// Remounted (key) whenever the saved state changes, so the draft always
// starts from what the server holds.
function PolicyCard({ policy, onSaved, savedMsg }) {
  const initial = toDraft(policy);
  const [draft, setDraft] = useState(initial);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');

  const dirty = !sameDraft(draft, initial);
  const setParam = (key, v) => setDraft(d => ({ ...d, params: { ...d.params, [key]: v } }));
  const setMode = (code, v) => setDraft(d => ({ ...d, modes: { ...d.modes, [code]: v } }));

  const save = async () => {
    setSaving(true); setError('');
    try {
      const params = Object.fromEntries(policy.params.map(p => [p.key, Number(draft.params[p.key]) || 0]));
      const { data } = await saveHRPolicy(policy.code, { enabled: draft.enabled, params, modes: draft.modes });
      onSaved(data); // remounts this card
    } catch (err) {
      setError(err?.response?.data?.error || 'Gagal menyimpan kebijakan');
      setSaving(false);
    }
  };

  const resetDefaults = () => setDraft(d => ({
    ...d,
    params: Object.fromEntries(policy.params.map(p => [p.key, p.default])),
    modes: Object.fromEntries(policy.rules.map(r => [r.code, r.default_mode])),
  }));

  return (
    <div className="card" style={{ marginBottom: '1.25rem', opacity: draft.enabled ? 1 : 0.85 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', gap: '1rem', flexWrap: 'wrap', alignItems: 'flex-start' }}>
        <div style={{ minWidth: 0, flex: 1 }}>
          <h2 style={{ margin: 0, fontSize: 17 }}>
            {policy.name}
            <span style={{ marginLeft: 8, fontSize: 12, fontWeight: 400, color: '#889' }}>
              <code>{policy.code}</code> · v{policy.version}
            </span>
          </h2>
          {policy.description && <p style={{ margin: '4px 0 0', fontSize: 13, color: '#667' }}>{policy.description}</p>}
        </div>
        <label style={{ display: 'flex', gap: 8, alignItems: 'center', fontSize: 14, fontWeight: 600, whiteSpace: 'nowrap' }}>
          <input type="checkbox" checked={draft.enabled} onChange={e => setDraft(d => ({ ...d, enabled: e.target.checked }))} />
          {draft.enabled ? 'Aktif' : 'Nonaktif — tidak ada aturan yang diperiksa'}
        </label>
      </div>

      {policy.params.length > 0 && (
        <>
          <h3 style={{ fontSize: 14, margin: '1.1rem 0 0.4rem' }}>Parameter</h3>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(210px, 1fr))', gap: '0 1rem' }}>
            {policy.params.map(p => (
              <div className="form-group" key={p.key}>
                <label>{p.label}{p.unit && <span style={{ color: '#889', fontWeight: 400 }}> ({p.unit})</span>}</label>
                {p.kind === 'money' ? (
                  <CurrencyInput value={draft.params[p.key]} onChange={e => setParam(p.key, e.target.value)} />
                ) : (
                  <input type="number" min={p.min} max={p.max || undefined} value={draft.params[p.key]}
                    onChange={e => setParam(p.key, e.target.value)} />
                )}
                <div style={{ fontSize: 12, color: '#889', marginTop: 4 }}>
                  {p.hint ? `${p.hint} ` : ''}Bawaan: {p.kind === 'money' ? fmtIDR(p.default) : p.default}.
                </div>
              </div>
            ))}
          </div>
        </>
      )}

      <h3 style={{ fontSize: 14, margin: '0.6rem 0 0.4rem' }}>Aturan</h3>
      <div style={{ overflowX: 'auto' }}>
        <table>
          <thead>
            <tr><th>Aturan</th><th>Penerapan</th></tr>
          </thead>
          <tbody>
            {policy.rules.map(r => (
              <tr key={r.code}>
                <td style={{ minWidth: 220 }}>
                  <div style={{ fontWeight: 600 }}>{r.name}</div>
                  {r.description && <div style={{ fontSize: 12, color: '#667' }}>{r.description}</div>}
                  {draft.modes[r.code] !== r.default_mode && (
                    <div style={{ fontSize: 11, color: '#889' }}>Bawaan: {MODE[r.default_mode]?.label}</div>
                  )}
                </td>
                <td style={{ whiteSpace: 'nowrap' }}>
                  <ModePicker value={draft.modes[r.code]} onChange={v => setMode(r.code, v)} disabled={!draft.enabled} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {error && <div className="error-msg" style={{ marginTop: '0.75rem' }}>{error}</div>}
      {savedMsg && !dirty && <div style={{ marginTop: '0.75rem', color: '#1b5e20', fontSize: 13 }}>{savedMsg}</div>}

      <div style={{ display: 'flex', gap: '0.5rem', alignItems: 'center', flexWrap: 'wrap', marginTop: '0.9rem' }}>
        <button className="btn btn-primary" onClick={save} disabled={saving || !dirty}>
          {saving ? 'Menyimpan…' : 'Simpan'}
        </button>
        <button className="btn btn-secondary" onClick={() => setDraft(initial)} disabled={saving || !dirty}>Batalkan</button>
        <button className="btn btn-secondary" onClick={resetDefaults} disabled={saving}>Kembalikan ke bawaan</button>
        {policy.updated_at && (
          <span style={{ fontSize: 12, color: '#889', marginLeft: 'auto' }}>
            Terakhir diubah {fmtTime(policy.updated_at)}{policy.updated_by_name ? ` oleh ${policy.updated_by_name}` : ''}
          </span>
        )}
      </div>
    </div>
  );
}

export default function PolicyRules() {
  const [policies, setPolicies] = useState([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [savedCode, setSavedCode] = useState('');

  useEffect(() => {
    getHRPolicies()
      .then(r => setPolicies(r.data || []))
      .catch(err => setError(err?.response?.data?.error || 'Gagal memuat kebijakan'))
      .finally(() => setLoading(false));
  }, []);

  const replace = (updated) => {
    setPolicies(ps => ps.map(p => (p.code === updated.code ? updated : p)));
    setSavedCode(updated.code);
  };

  return (
    <>
      <div className="page-header">
        <h1>Aturan Kebijakan</h1>
      </div>
      <p style={{ color: '#667', fontSize: '0.9rem', marginBottom: '1rem', maxWidth: 820 }}>
        Syarat yang diperiksa sistem sebelum sebuah pengajuan diterima. Setiap aturan bisa dibuat
        {' '}<strong style={{ color: MODE.enforce.color }}>Wajib</strong> (pelanggaran menolak pengajuan),
        {' '}<strong style={{ color: MODE.warn.color }}>Peringatan</strong> (ditampilkan, pengajuan tetap diterima) atau
        {' '}<strong>Nonaktif</strong>. Perubahan dicatat di log aktivitas dan berlaku untuk pengajuan berikutnya;
        pengajuan yang sudah tersimpan tidak dinilai ulang.
      </p>
      {error && <div className="error-msg" style={{ marginBottom: '1rem' }}>{error}</div>}
      {loading ? <div className="card">Memuat…</div>
        : policies.length === 0 && !error ? <div className="card">Belum ada kebijakan terdaftar.</div>
        : policies.map(p => (
          <PolicyCard key={`${p.code}@${p.updated_at}`} policy={p} onSaved={replace}
            savedMsg={savedCode === p.code ? 'Tersimpan. Berlaku untuk pengajuan berikutnya.' : ''} />
        ))}
    </>
  );
}

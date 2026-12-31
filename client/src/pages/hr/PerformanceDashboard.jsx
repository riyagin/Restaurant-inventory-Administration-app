import { useEffect, useState, Fragment } from 'react';
import { Link } from 'react-router-dom';
import {
  getPerformanceScores, getBranches, getEmployeePerformance,
  createPerformanceViolation, evaluatePerformance,
  getPerformancePolicies, getServiceCharge,
} from '../../api';

import { todayWIB } from '../../time';
import EmployeePicker from '../../components/EmployeePicker';
import { fmtIDR } from '../../format';
const RULE_LABELS = {
  late: 'Terlambat',
  early_leave: 'Pulang Awal',
  missing_checkout: 'Tidak Absen Pulang',
  missing_checkin: 'Tidak Absen Masuk',
  no_punch: 'Tidak Absen Masuk & Pulang',
  half_day_late: 'Setengah Hari (Datang Siang)',
  half_day_early: 'Setengah Hari (Pulang Awal)',
  absent_no_leave: 'Absen Tanpa Libur',
  consecutive_absent: 'Absen Berturut-turut',
  unpaid_leave: 'Izin Satu Hari',
  sick_no_note: 'Sakit Tanpa Surat Dokter',
  manual: 'Manual',
};

const pgDateStr = (d) => (d && (typeof d === 'string' ? d : d.Time) ? String(typeof d === 'string' ? d : d.Time).slice(0, 10) : '');

function scoreColor(score) {
  if (score >= 90) return { bg: '#e6f4ea', color: '#1e7e34' };
  if (score >= 70) return { bg: '#fff8e1', color: '#a06800' };
  return { bg: '#fce8e6', color: '#c5221f' };
}

function ScoreBadge({ score }) {
  const c = scoreColor(score);
  return (
    <span style={{ background: c.bg, color: c.color, padding: '0.2rem 0.6rem', borderRadius: '4px', fontWeight: 700, fontSize: '0.9rem' }}>
      {score}
    </span>
  );
}

const fmtDate = (d) => d ? new Date(d).toLocaleDateString('id-ID', { day: '2-digit', month: 'short' }) : '-';

// Uang makan (daily_allowance components, paid in cash every day outside
// payroll) earned in the month, next to base salary, so a review shows what the
// employee actually takes home, not only the score.
function DailyAllowancePanel({ a }) {
  if (!a?.has_wage) {
    return <div style={{ padding: '0.75rem', color: '#888', fontSize: '0.85rem' }}>Belum ada struktur upah — uang makan tidak dapat dihitung.</div>;
  }
  if (!a.items?.length) {
    return <div style={{ padding: '0.75rem', color: '#888', fontSize: '0.85rem' }}>Tidak menerima uang makan harian (tidak ada komponen bertipe uang harian).</div>;
  }
  return (
    <div style={{ padding: '0.75rem', display: 'flex', flexWrap: 'wrap', gap: '1.5rem', alignItems: 'flex-start', borderBottom: '1px solid #eee' }}>
      <div>
        <div style={{ fontSize: '0.75rem', color: '#888' }}>Gaji Pokok</div>
        <div style={{ fontWeight: 600 }}>{fmtIDR(a.base_salary)}</div>
      </div>
      {a.items.map(it => (
        <div key={it.name}>
          <div style={{ fontSize: '0.75rem', color: '#888' }}>{it.name} (tunai harian)</div>
          <div style={{ fontWeight: 600, color: it.pay_percent != null && it.pay_percent < 100 ? '#c5221f' : undefined }}>{fmtIDR(it.amount)}</div>
          <div style={{ fontSize: '0.75rem', color: '#667' }}>
            {it.calc_method === 'per_present_day' ? `${it.days} hari hadir × ${fmtIDR(it.rate)}` : 'tetap per bulan'}
            {it.pay_percent != null && it.pay_percent < 100 && ` — grade ${it.grade}: ${it.pay_percent}% dari ${fmtIDR(it.full_amount)}`}
          </div>
        </div>
      ))}
      <div>
        <div style={{ fontSize: '0.75rem', color: '#888' }}>Gaji Pokok + Uang Makan</div>
        <div style={{ fontWeight: 700 }}>{fmtIDR(Number(a.base_salary) + Number(a.total))}</div>
        <div style={{ fontSize: '0.75rem', color: '#667' }}>sebelum tunjangan, lembur & potongan</div>
      </div>
    </div>
  );
}

// One employee's slice of their branch's Service Charge pot.
function ServiceChargeCell({ s, pool }) {
  if (!s) return <span style={{ color: '#bbb' }} title="Tidak ikut service charge">—</span>;
  if (!s.hasPool) return <span style={{ color: '#a06800', fontSize: '0.8rem' }}>Pot belum diatur</span>;
  if (s.weight === 0) {
    return (
      <>
        <div style={{ color: '#c5221f', fontWeight: 500 }}>{fmtIDR(0)}</div>
        <div style={{ fontSize: '0.75rem', color: '#999' }}>Tidak berhak (grade {s.grade})</div>
      </>
    );
  }
  return (
    <>
      <div style={{ fontWeight: 500 }}>{fmtIDR(s.amount)}</div>
      <div style={{ fontSize: '0.75rem', color: '#999' }}
        title={pool ? `Pot ${fmtIDR(pool.pool_amount)} ÷ ${pool.total_weight / 100} bagian` : undefined}>
        {s.weight === 100 ? '1 bagian' : `${s.weight}% bagian`}{s.grade ? ` · grade ${s.grade}` : ''}
      </div>
    </>
  );
}

const STATUS_LABELS = { present: 'Hadir', absent: 'Alpa', leave: 'Libur', holiday: 'Libur Nasional' };

// What the attendance day looks like now, for a deduction tied to one.
function dayDetail(v) {
  if (!v.attendance_status) return v.source === 'manual' ? 'Manual' : '—';
  const parts = [STATUS_LABELS[v.attendance_status] || v.attendance_status];
  if (v.late_minutes > 0) parts.push(`terlambat ${v.late_minutes} mnt`);
  if (v.early_leave_minutes > 0) parts.push(`pulang awal ${v.early_leave_minutes} mnt`);
  return parts.join(', ');
}

const ruleLabel = (v) => v.policy_name || (v.source === 'manual' ? 'Manual' : (RULE_LABELS[v.rule_type] || '-'));

// ScoreExplanation shows how the stored score is reached: 100 − the points
// listed, the attendance days of the period it was judged on, and anything the
// list does not explain (an override, a stale stored value, stale deductions).
function ScoreExplanation({ data }) {
  const b = data?.breakdown;
  if (!b) return null;
  const att = data.attendance || {};
  const viols = data.violations || [];
  const byRule = {};
  for (const v of viols) {
    const k = ruleLabel(v);
    byRule[k] = byRule[k] || { count: 0, points: 0 };
    byRule[k].count += 1;
    byRule[k].points += v.points;
  }
  const rules = Object.entries(byRule).sort((a, c) => c[1].points - a[1].points);
  const warn = { background: '#fff8e1', border: '1px solid #f0d78c', borderRadius: 4, padding: '0.5rem 0.75rem', marginTop: '0.5rem', fontSize: '0.85rem' };
  return (
    <div style={{ padding: '0.75rem', borderBottom: '1px solid #eee', fontSize: '0.88rem' }}>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: '1.5rem' }}>
        <div>
          <div style={{ fontSize: '0.75rem', color: '#888' }}>Perhitungan skor ({fmtDate(data.period_start)} – {fmtDate(data.period_end)})</div>
          <div style={{ fontWeight: 600 }}>
            {b.base} − {b.total_points} poin = {b.base - b.total_points}
            {b.base - b.total_points < 0 && ' → 0 (batas bawah)'}
          </div>
        </div>
        <div>
          <div style={{ fontSize: '0.75rem', color: '#888' }}>Kehadiran di periode ini</div>
          <div>
            {['present', 'leave', 'holiday', 'absent'].map(k => (
              <span key={k} style={{ marginRight: '0.75rem', color: k === 'absent' && att[k] ? '#c5221f' : undefined }}>
                {STATUS_LABELS[k]}: <b>{att[k] || 0}</b>
              </span>
            ))}
          </div>
        </div>
        {rules.length > 0 && (
          <div>
            <div style={{ fontSize: '0.75rem', color: '#888' }}>Asal pengurangan</div>
            {rules.map(([name, r]) => (
              <div key={name}>{name}: {r.count}× = <b style={{ color: '#c5221f' }}>−{r.points}</b></div>
            ))}
          </div>
        )}
      </div>
      {b.override_score != null && (
        <div style={warn}>
          Skor ditetapkan manual (Data Historis) menjadi <b>{b.override_score}</b>, menggantikan hasil poin di atas.
          {b.override_note && <> Catatan: {b.override_note}</>}
        </div>
      )}
      {b.stored_mismatch && (
        <div style={warn}>
          Skor tersimpan <b>{b.stored_score}</b> tidak cocok dengan pengurangan yang tercatat
          (seharusnya <b>{b.override_score ?? b.computed_score}</b>). Data belum disinkronkan — jalankan
          {' '}<i>Evaluasi Bulan Ini</i>.
        </div>
      )}
      {b.stale_count > 0 && (
        <div style={warn}>
          {b.stale_count} pengurangan (−{b.stale_points} poin) tidak lagi sesuai dengan data kehadiran saat ini
          (ditandai di tabel). Setelah evaluasi ulang skor menjadi <b>{b.score_if_reevaluated}</b>.
        </div>
      )}
    </div>
  );
}

function ViolationBreakdown({ employeeId, month }) {
  const [data, setData] = useState(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    setLoading(true);
    getEmployeePerformance(employeeId, { month })
      .then(r => setData(r.data))
      .catch(() => setData(null))
      .finally(() => setLoading(false));
  }, [employeeId, month]);

  if (loading) return <div style={{ padding: '0.75rem', color: '#888' }}>Memuat rincian…</div>;
  const viols = data?.violations || [];
  const header = <><DailyAllowancePanel a={data?.daily_allowance} /><ScoreExplanation data={data} /></>;
  if (viols.length === 0) return <>{header}<div style={{ padding: '0.75rem', color: '#888' }}>Tidak ada pelanggaran di periode ini.</div></>;

  return (
    <>
    {header}
    <table style={{ width: '100%', background: '#fafbfc' }}>
      <thead>
        <tr><th>Tanggal</th><th>Kebijakan</th><th>Poin</th><th>Data hari itu (sekarang)</th><th>Catatan</th></tr>
      </thead>
      <tbody>
        {viols.map(v => (
          <tr key={v.id} style={v.still_applies ? undefined : { background: '#fff8e1' }}>
            <td>{fmtDate(v.date)}</td>
            <td>{ruleLabel(v)}{v.source === 'manual' && v.policy_name ? ' (manual)' : ''}</td>
            <td style={{ color: '#c5221f', fontWeight: 600, textDecoration: v.still_applies ? undefined : 'line-through' }}>−{v.points}</td>
            <td style={{ fontSize: '0.85rem' }}>
              {dayDetail(v)}
              {!v.still_applies && <div style={{ color: '#a06800', fontSize: '0.78rem' }}>Usang — data hari ini sudah berubah, hilang setelah evaluasi ulang</div>}
            </td>
            <td style={{ fontSize: '0.85rem', color: '#667' }}>{v.note || '—'}</td>
          </tr>
        ))}
      </tbody>
    </table>
    </>
  );
}

// ManualViolationModal adds a hand-applied performance penalty. Pass `presetEmployee`
// ({ id, label }) to lock the penalty to a specific employee (opened from a row on the
// evaluation dashboard or attendance correction) — the employee picker is then hidden.
// `presetDate` (YYYY-MM-DD) prefills the date.
export function ManualViolationModal({ onClose, onSaved, presetEmployee = null, presetDate = null }) {
  const [policies, setPolicies] = useState([]);
  const [form, setForm] = useState({
    employee_id: presetEmployee?.id || '',
    policy_id: '',
    date: presetDate || todayWIB(),
    points: 5,
    note: '',
  });
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    // Only 'manual' policies are hand-applied here; auto policies fire from attendance.
    getPerformancePolicies()
      .then(r => setPolicies((r.data?.data || r.data || []).filter(p => p.rule_type === 'manual' && p.is_active)))
      .catch(() => setPolicies([]));
  }, []);

  // Selecting a named policy prefills the points (and the note if still blank).
  const onPolicyChange = (id) => {
    const p = policies.find(x => String(x.id) === String(id));
    setForm(f => ({
      ...f,
      policy_id: id,
      points: p ? p.points : f.points,
      note: (!f.note.trim() && p) ? p.name : f.note,
    }));
  };

  const submit = async (e) => {
    e.preventDefault();
    setError('');
    if (!form.employee_id) { setError('Pilih karyawan'); return; }
    if (!form.note.trim()) { setError('Catatan wajib diisi'); return; }
    setSaving(true);
    try {
      await createPerformanceViolation({
        employee_id: form.employee_id,
        policy_id: form.policy_id || undefined,
        date: form.date,
        points: Number(form.points),
        note: form.note.trim(),
      });
      onSaved();
      onClose();
    } catch (err) {
      setError(err.response?.data?.error || 'Gagal menyimpan pelanggaran');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.45)', display: 'flex', alignItems: 'center', justifyContent: 'center', zIndex: 1000 }}>
      <div className="card" style={{ width: '100%', maxWidth: 440, padding: '2rem', margin: '1rem' }}>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '1.5rem' }}>
          <h2 style={{ margin: 0, fontSize: '1.05rem' }}>Tambah Pelanggaran Manual</h2>
          <button onClick={onClose} style={{ background: 'none', border: 'none', fontSize: '1.2rem', cursor: 'pointer', color: '#aaa' }}>✕</button>
        </div>
        {error && <div className="error-msg" style={{ marginBottom: '1rem' }}>{error}</div>}
        <form onSubmit={submit}>
          <div className="form-group">
            <label>Karyawan</label>
            {presetEmployee ? (
              <div style={{ fontWeight: 600, padding: '0.4rem 0' }}>{presetEmployee.label}</div>
            ) : (
              <EmployeePicker value={form.employee_id} onChange={id => setForm(f => ({ ...f, employee_id: id }))} required />
            )}
          </div>
          <div className="form-group">
            <label>Tanggal</label>
            <input type="date" value={form.date} onChange={e => setForm(f => ({ ...f, date: e.target.value }))} required />
          </div>
          <div className="form-group">
            <label>Jenis Pelanggaran (opsional)</label>
            <select value={form.policy_id} onChange={e => onPolicyChange(e.target.value)}>
              <option value="">— Bebas / lainnya —</option>
              {policies.map(p => <option key={p.id} value={p.id}>{p.name} (−{p.points})</option>)}
            </select>
          </div>
          <div className="form-group">
            <label>Poin Pengurangan</label>
            <input type="number" min="1" value={form.points} onChange={e => setForm(f => ({ ...f, points: e.target.value }))} required />
          </div>
          <div className="form-group">
            <label>Catatan</label>
            <textarea value={form.note} onChange={e => setForm(f => ({ ...f, note: e.target.value }))} rows={3} placeholder="Alasan pelanggaran…" />
          </div>
          <div style={{ display: 'flex', gap: '0.5rem', marginTop: '1rem' }}>
            <button type="submit" className="btn btn-primary" disabled={saving} style={{ flex: 1, justifyContent: 'center' }}>
              {saving ? 'Menyimpan…' : 'Simpan'}
            </button>
            <button type="button" onClick={onClose} className="btn btn-secondary">Batal</button>
          </div>
        </form>
      </div>
    </div>
  );
}

export default function PerformanceDashboard() {
  // '' until the server answers with the pay period today falls in (after the
  // cut-off that is next month's label), so the page follows payroll.
  const [month, setMonth] = useState('');
  const [branchId, setBranchId] = useState('');
  const [search, setSearch] = useState('');
  const [branches, setBranches] = useState([]);
  const [rows, setRows] = useState([]);
  const [allowanceTotal, setAllowanceTotal] = useState(0);
  // The score labelled `month` covers the points period (payroll cut-off
  // window, e.g. 26 Nov – 25 Des for Desember), as returned by the server.
  const [period, setPeriod] = useState(null);
  // Service Charge pot per branch (set on /hr/service-charge) and each member's
  // share. Recomputed by the server from the current scores, so re-evaluating
  // moves the shares: a share someone forfeits goes to the rest of the branch.
  const [sc, setSc] = useState(null);
  const [loading, setLoading] = useState(false);
  const [expanded, setExpanded] = useState(null);
  const [showModal, setShowModal] = useState(false);
  const [penaltyFor, setPenaltyFor] = useState(null); // { id, label } for a per-row penalty
  const [evaluating, setEvaluating] = useState(false);

  useEffect(() => {
    getBranches().then(r => setBranches(r.data || [])).catch(() => {});
  }, []);

  const load = () => {
    setLoading(true);
    const params = month ? { month } : {};
    if (branchId) params.branch_id = branchId;
    if (search.trim()) params.q = search.trim();
    getPerformanceScores(params)
      .then(r => {
        if (!month && r.data?.month) setMonth(r.data.month);
        setRows(r.data?.data || []);
        setAllowanceTotal(r.data?.daily_allowance_total || 0);
        setPeriod(r.data?.period_start ? { start: r.data.period_start, end: r.data.period_end } : null);
      })
      .catch(() => { setRows([]); setAllowanceTotal(0); setPeriod(null); })
      .finally(() => setLoading(false));
    if (!month) return; // the reload with the resolved month fetches it
    getServiceCharge(branchId ? { month, branch_id: branchId } : { month })
      .then(r => setSc(r.data))
      .catch(() => setSc(null));
  };

  // employee id → { amount, weight }, and branch id → its pot (null = not set).
  const scByEmployee = {};
  const scPoolByBranch = {};
  for (const b of sc?.branches || []) {
    scPoolByBranch[b.branch_id] = b.pool ? b : null;
    for (const s of b.shares || []) scByEmployee[s.employee_id] = { ...s, hasPool: !!b.pool };
  }
  const scMissing = (sc?.branches || []).filter(b => !b.pool && b.member_count > 0);
  const scShownTotal = rows.reduce((t, r) => t + (scByEmployee[r.id]?.hasPool ? scByEmployee[r.id].amount : 0), 0);

  useEffect(() => { load(); }, [month, branchId]); // eslint-disable-line react-hooks/exhaustive-deps -- reload on filter change only

  const handleEvaluate = async () => {
    setEvaluating(true);
    try {
      // Re-evaluate the points period the score covers (payroll cut-off window,
      // e.g. 26 Nov – 25 Des), not the calendar month: evaluating 1–31 left the
      // period's first days with their old deductions. The evaluate endpoint
      // already clears the range's automatic violations before rebuilding them.
      if (!period) throw new Error('periode poin belum dimuat');
      await evaluatePerformance(period.start, period.end);
      load();
    } catch {
      alert('Evaluasi gagal. Coba lagi.');
    } finally {
      setEvaluating(false);
    }
  };

  return (
    <>
      <div className="page-header">
        <h1>Evaluasi Karyawan</h1>
        <div style={{ display: 'flex', gap: '0.5rem' }}>
          <button onClick={handleEvaluate} className="btn btn-secondary" disabled={evaluating}>
            {evaluating ? 'Mengevaluasi…' : 'Evaluasi Bulan Ini'}
          </button>
          <button onClick={() => setShowModal(true)} className="btn btn-primary">Tambah Pelanggaran Manual</button>
          <Link to="/hr/service-charge" className="btn btn-secondary">Service Charge</Link>
          <Link to="/hr/performance/adjustments" className="btn btn-secondary">Penyesuaian</Link>
          <Link to="/hr/performance/policies" className="btn btn-secondary">Kebijakan</Link>
        </div>
      </div>

      <div className="card" style={{ marginBottom: '1.25rem' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.85rem', alignItems: 'flex-end' }}>
          <div>
            <label style={{ display: 'block', fontSize: '0.75rem', color: '#888' }}>Bulan</label>
            <input type="month" value={month} onChange={e => setMonth(e.target.value)} />
            {period && (
              <div style={{ fontSize: '0.75rem', color: '#888', marginTop: '0.2rem' }}>
                Periode poin: {fmtDate(period.start)} – {fmtDate(period.end)}
              </div>
            )}
          </div>
          <div>
            <label style={{ display: 'block', fontSize: '0.75rem', color: '#888' }}>Cabang</label>
            <select value={branchId} onChange={e => setBranchId(e.target.value)}>
              <option value="">Semua Cabang</option>
              {branches.map(b => <option key={b.id} value={b.id}>{b.name}</option>)}
            </select>
          </div>
          <div>
            <label style={{ display: 'block', fontSize: '0.75rem', color: '#888' }}>Cari Nama / Kode</label>
            <input value={search} onChange={e => setSearch(e.target.value)}
              onKeyDown={e => { if (e.key === 'Enter') load(); }} placeholder="cari…" />
          </div>
          <button onClick={load} className="btn btn-primary btn-sm">Terapkan</button>
        </div>
      </div>

      {sc && !sc.component && (
        <div className="card" style={{ marginBottom: '1.25rem', background: '#fff8e1', fontSize: '0.9rem' }}>
          Komponen Service Charge belum dipilih — <Link to="/hr/service-charge">atur di halaman Service Charge</Link>.
        </div>
      )}
      {sc?.component && scMissing.length > 0 && (
        <div className="card" style={{ marginBottom: '1.25rem', background: '#fff8e1', fontSize: '0.9rem' }}>
          Service charge {month} belum diatur untuk <b>{scMissing.map(b => b.branch_name).join(', ')}</b> — payroll cabang tersebut
          memakai nominal tetap × grade. <Link to="/hr/service-charge">Atur sekarang</Link>.
        </div>
      )}

      <div className="card" style={{ overflowX: 'auto' }}>
        {loading ? (
          <p style={{ color: '#888', textAlign: 'center', padding: '1.5rem' }}>Memuat…</p>
        ) : rows.length === 0 ? (
          <p style={{ color: '#888', textAlign: 'center', padding: '1.5rem' }}>Tidak ada data karyawan untuk filter ini.</p>
        ) : (
          <table>
            <thead>
              <tr><th></th><th>Karyawan</th><th>Cabang</th><th>Skor</th><th>Pelanggaran</th><th title="Uang makan tunai harian yang diterima bulan ini">Uang Makan</th><th title="Bagian dari pot service charge cabang, sesuai bobot grade">Service Charge</th><th></th></tr>
            </thead>
            <tbody>
              {rows.map(r => (
                <Fragment key={r.id}>
                  <tr style={{ cursor: 'pointer' }} onClick={() => setExpanded(expanded === r.id ? null : r.id)}>
                    <td style={{ width: 24, color: '#999' }}>{expanded === r.id ? '▾' : '▸'}</td>
                    <td>
                      <Link to={`/hr/employees/${r.id}`} onClick={e => e.stopPropagation()} style={{ fontWeight: 500 }}>{r.full_name}</Link>
                      <div style={{ fontSize: '0.75rem', color: '#999', fontFamily: 'monospace' }}>{r.employee_code}</div>
                    </td>
                    <td style={{ fontSize: '0.85rem' }}>
                      {r.branch_name}
                      {r.attendance_mode === 'batch' && (
                        <div style={{ fontSize: '0.72rem', color: '#a06800' }}
                          title="Absensi cabang ini dari impor sidik jari: hari setelah tanggal ini belum dinilai">
                          {pgDateStr(r.attendance_data_through)
                            ? `Sidik jari s/d ${fmtDate(pgDateStr(r.attendance_data_through))}`
                            : 'Menunggu impor sidik jari'}
                        </div>
                      )}
                    </td>
                    <td>
                      <ScoreBadge score={r.score} />
                      {r.override_score != null && <div style={{ fontSize: '0.72rem', color: '#888' }}>ditetapkan manual</div>}
                      {r.stored_mismatch && (
                        <div style={{ fontSize: '0.72rem', color: '#a06800' }} title="Skor tersimpan tidak cocok dengan pengurangan yang tercatat — jalankan evaluasi ulang">
                          ⚠ belum sinkron (seharusnya {r.override_score ?? r.computed_score})
                        </div>
                      )}
                    </td>
                    <td>
                      {r.violation_count}
                      {r.points_total > 0 && <div style={{ fontSize: '0.75rem', color: '#c5221f' }}>−{r.points_total} poin</div>}
                    </td>
                    <td style={{ whiteSpace: 'nowrap' }}>
                      {r.daily_allowance == null ? <span style={{ color: '#bbb' }}>—</span> : (
                        <>
                          <div style={{ fontWeight: 500 }}>{fmtIDR(r.daily_allowance)}</div>
                          <div style={{ fontSize: '0.75rem', color: '#999' }}>{r.daily_allowance_days} hari hadir</div>
                        </>
                      )}
                    </td>
                    <td style={{ whiteSpace: 'nowrap' }}>
                      <ServiceChargeCell s={scByEmployee[r.id]} pool={scPoolByBranch[r.branch_id]} />
                    </td>
                    <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>
                      <button
                        className="btn btn-secondary btn-sm"
                        onClick={e => { e.stopPropagation(); setPenaltyFor({ id: r.id, label: `${r.full_name} (${r.employee_code})` }); }}
                      >
                        + Pelanggaran
                      </button>
                    </td>
                  </tr>
                  {expanded === r.id && (
                    <tr>
                      <td colSpan={8} style={{ padding: 0 }}>
                        <ViolationBreakdown employeeId={r.id} month={month} />
                      </td>
                    </tr>
                  )}
                </Fragment>
              ))}
            </tbody>
            <tfoot>
              <tr>
                <td colSpan={5} style={{ textAlign: 'right', fontSize: '0.85rem', color: '#667' }}>
                  Total uang makan bulan ini (dibukukan sebagai beban saat payroll diposting)
                </td>
                <td style={{ fontWeight: 700, whiteSpace: 'nowrap' }}>{fmtIDR(allowanceTotal)}</td>
                <td style={{ fontWeight: 700, whiteSpace: 'nowrap' }} title="Total bagian service charge karyawan yang tampil">{fmtIDR(scShownTotal)}</td>
                <td></td>
              </tr>
            </tfoot>
          </table>
        )}
      </div>

      {showModal && <ManualViolationModal onClose={() => setShowModal(false)} onSaved={load} />}
      {penaltyFor && (
        <ManualViolationModal
          presetEmployee={penaltyFor}
          onClose={() => setPenaltyFor(null)}
          onSaved={load}
        />
      )}
    </>
  );
}

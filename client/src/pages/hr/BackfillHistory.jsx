import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { getBackfillMonth, getBackfillDay, previewBackfill, applyBackfill, getBranches } from '../../api';
import { monthWIB } from '../../time';
import SearchBox from '../../components/SearchBox';
import { useDebounced } from './requestRows';

// Data Historis — superuser only.
//
// Before the attendance system was in use nobody punched, so every past day
// became Alpha: scores fell to 0 and grades to the bottom tier. Here a
// superuser paints what really happened, one month at a time (Hadir / Alpa /
// Libur / back to automatic), and can fix a month's score directly when only
// the final result is known. Nothing is written until the preview — a dry run
// of the exact save on the server — has been reviewed and "Simpan" pressed.
// Days with real data (a punch, approved leave, a manual correction) are
// locked to the brushes: backfilled data never overwrites real data. The one
// exception is fine control — "Ubah Jam" sets a past day's check-in / check-out
// by hand (also on punched days), with a note, previewed like the rest.

const BRUSHES = [
  { set: 'present', label: 'Hadir', glyph: 'H' },
  { set: 'absent', label: 'Alpa', glyph: 'A' },
  { set: 'leave', label: 'Libur', glyph: 'L' },
  { set: 'clear', label: 'Kembalikan otomatis', glyph: '↺' },
  { set: 'time', label: 'Ubah Jam', glyph: '⏱' },
];
const PENDING_GLYPH = { present: 'H', absent: 'A', leave: 'L', clear: '↺', time: '⏱' };
// Days whose times may be set by hand (everything past except leave).
const TIMEABLE = new Set(['empty', 'absent', 'backfill_present', 'backfill_absent', 'punch', 'manual', 'closed']);

// What a stored day shows, and its tooltip.
const KIND = {
  empty:            { glyph: '·',  title: 'Belum ada data' },
  absent:           { glyph: 'A',  title: 'Alpa (otomatis, tanpa absen)' },
  backfill_present: { glyph: 'H',  title: 'Hadir (data historis)' },
  backfill_absent:  { glyph: 'A',  title: 'Alpa (data historis)' },
  punch:            { glyph: '✓',  title: 'Ada absen — data asli, terkunci' },
  manual:           { glyph: 'K',  title: 'Dikoreksi manual — terkunci' },
  leave:            { glyph: 'L',  title: 'Libur tercatat — terkunci' },
  closed:           { glyph: 'X',  title: 'Cabang tutup — terkunci' },
  before_join:      { glyph: '',   title: 'Sebelum tanggal masuk' },
  future:           { glyph: '',   title: 'Belum lewat' },
};
const EDITABLE = new Set(['empty', 'absent', 'backfill_present', 'backfill_absent']);
const FILLABLE = new Set(['empty', 'absent']); // what "isi Hadir" fills

const SET_LABEL = { present: 'Hadir', absent: 'Alpa', leave: 'Libur', clear: 'Otomatis', score: 'Skor', time: 'Jam' };
const PERIOD_STATUS = { open: 'terbuka', closed: 'ditutup', paid: 'dibayar' };

const prevMonth = (ym) => {
  const [y, m] = ym.split('-').map(Number);
  const d = new Date(Date.UTC(y, m - 2, 1));
  return d.toISOString().slice(0, 7);
};
const fmtMonth = (ym) => new Date(ym + '-01T00:00:00').toLocaleDateString('id-ID', { month: 'long', year: 'numeric' });
const fmtDay = (iso) => new Date(iso + 'T00:00:00').toLocaleDateString('id-ID', { weekday: 'short', day: 'numeric', month: 'short' });
const WEEKDAY = ['M', 'S', 'S', 'R', 'K', 'J', 'S']; // Minggu..Sabtu
const errMsg = (e, fallback) => e?.response?.data?.error || fallback;

// Whether `set` on a day of `kind` changes anything (else it is not sent).
function changes(kind, set) {
  if (set === 'clear') return kind === 'backfill_present' || kind === 'backfill_absent';
  if (set === 'present') return kind !== 'backfill_present';
  if (set === 'absent') return kind !== 'absent' && kind !== 'backfill_absent';
  return true;
}

function OverrideModal({ emp, month, current, onSave, onClose }) {
  const [score, setScore] = useState(current?.score ?? '');
  const [note, setNote] = useState(current?.note ?? '');
  const n = Number(score);
  const valid = score !== '' && Number.isInteger(n) && n >= 0 && n <= 100 && note.trim().length > 0;
  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="bf-ov-title" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="card modal-card">
        <h2 id="bf-ov-title">Tetapkan skor {fmtMonth(month)}</h2>
        <p style={{ fontSize: '0.85rem', color: 'var(--ink-3)', marginBottom: '0.75rem' }}>
          <strong>{emp.full_name}</strong> ({emp.employee_code}). Skor ini dipakai menggantikan 100 − poin pelanggaran untuk bulan ini —
          grade, gaji, kasbon, dan service charge membaca skor ini.
        </p>
        <label style={{ display: 'block', fontSize: '0.82rem', marginBottom: '0.6rem' }}>
          Skor (0–100)
          <input type="number" min="0" max="100" value={score} onChange={(e) => setScore(e.target.value)} autoFocus style={{ display: 'block', width: 120, marginTop: 4 }} />
        </label>
        <label style={{ display: 'block', fontSize: '0.82rem', marginBottom: '1rem' }}>
          Sumber data / alasan (wajib)
          <input type="text" value={note} onChange={(e) => setNote(e.target.value)} placeholder="mis. rekap absen manual Agustus" style={{ display: 'block', width: '100%', marginTop: 4 }} />
        </label>
        <div style={{ display: 'flex', gap: '0.5rem', justifyContent: 'space-between', flexWrap: 'wrap' }}>
          <div>
            {current && <button type="button" className="btn btn-secondary" onClick={() => onSave({ score: null, note: '' })}>Hapus skor tetap</button>}
          </div>
          <div style={{ display: 'flex', gap: '0.5rem' }}>
            <button type="button" className="btn btn-secondary" onClick={onClose}>Batal</button>
            <button type="button" className="btn btn-primary" disabled={!valid} onClick={() => onSave({ score: n, note: note.trim() })}>Tetapkan</button>
          </div>
        </div>
      </div>
    </div>
  );
}

const SOURCE_LABEL = { fingerprint: 'sidik jari', face: 'wajah', manual: 'manual' };
const wibClock = (iso) => (iso ? new Date(iso).toLocaleTimeString('id-ID', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: 'Asia/Jakarta' }).replace('.', ':') : '');
const SLOT_MODES = [
  { mode: 'keep', label: 'Tetap' },
  { mode: 'set', label: 'Ubah' },
  { mode: 'clear', label: 'Kosongkan' },
  { mode: 'device', label: 'Kembali ke mesin' },
];

// One day's check-in / check-out, set by hand. Shows what is stored, the raw
// machine punches and the day's shift; the change is queued, not saved.
function TimeModal({ emp, date, current, onSave, onRemove, onClose }) {
  const [day, setDay] = useState(null);
  const [loadErr, setLoadErr] = useState('');
  const [inMode, setInMode] = useState(current?.check_in_mode || 'keep');
  const [inTime, setInTime] = useState(current?.check_in || '');
  const [outMode, setOutMode] = useState(current?.check_out_mode || 'keep');
  const [outTime, setOutTime] = useState(current?.check_out || '');
  const [note, setNote] = useState(current?.note || '');

  useEffect(() => {
    getBackfillDay({ employee_id: emp.id, date })
      .then((r) => {
        setDay(r.data);
        // Prefill "Ubah" with what is stored, else the shift's hours.
        setInTime((v) => v || wibClock(r.data.check_in) || r.data.shift_start || '08:00');
        setOutTime((v) => v || wibClock(r.data.check_out) || r.data.shift_end || '17:00');
      })
      .catch((e) => setLoadErr(errMsg(e, 'Gagal memuat data hari.')));
  }, [emp.id, date]);

  const changed = inMode !== 'keep' || outMode !== 'keep';
  const valid = day?.editable && changed && note.trim().length > 0
    && (inMode !== 'set' || /^\d{2}:\d{2}$/.test(inTime)) && (outMode !== 'set' || /^\d{2}:\d{2}$/.test(outTime));
  const inRef = inMode === 'set' ? inTime : inMode === 'keep' ? wibClock(day?.check_in) : '';
  const wraps = outMode === 'set' && inRef && outTime && outTime <= inRef;
  const hasMachine = (day?.punches || []).length > 0;

  const slot = (label, stored, source, mode, setMode, time, setTime) => (
    <div className="bf-time-row">
      <strong>{label}</strong>
      <div>
        <div style={{ color: 'var(--ink-3)', marginBottom: 4 }}>
          Sekarang: <strong style={{ color: 'var(--ink)' }}>{stored ? wibClock(stored) : '—'}</strong>
          {source && <span className="bf-src">{SOURCE_LABEL[source] || source}</span>}
        </div>
        <div className="bf-time-modes">
          {SLOT_MODES.filter((m) => m.mode !== 'device' || hasMachine || source === 'manual').map((m) => (
            <button key={m.mode} type="button" className={`btn btn-sm ${mode === m.mode ? 'btn-primary' : 'btn-secondary'}`} onClick={() => setMode(m.mode)}>{m.label}</button>
          ))}
          {mode === 'set' && <input type="time" value={time} onChange={(e) => setTime(e.target.value)} aria-label={`${label} baru`} />}
        </div>
      </div>
    </div>
  );

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="bf-tm-title" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="card modal-card bf-modal" style={{ maxWidth: 520 }}>
        <h2 id="bf-tm-title">Ubah jam — {fmtDay(date)}</h2>
        <p style={{ fontSize: '0.85rem', color: 'var(--ink-3)', margin: '0 0 0.6rem' }}>
          <strong>{emp.full_name}</strong> ({emp.employee_code})
          {day && <> · Shift: {day.no_shift ? 'tanpa shift (tidak dinilai terlambat/pulang awal)' : `${day.shift_start}–${day.shift_end}`}</>}
        </p>
        {loadErr && <div className="error-msg">{loadErr}</div>}
        {!day && !loadErr && <p style={{ color: 'var(--ink-4)' }}>Memuat…</p>}
        {day && !day.editable && <div className="error-msg">Tidak dapat diubah: {day.locked_reason}</div>}
        {day && day.editable && (
          <>
            {(day.is_late || day.is_early_leave || day.is_missing_checkin || day.is_missing_checkout) && (
              <p style={{ fontSize: '0.8rem', color: 'var(--danger)', margin: '0 0 0.6rem' }}>
                Tercatat: {[day.is_late && `terlambat ${day.late_minutes} mnt`, day.is_early_leave && `pulang awal ${day.early_leave_minutes} mnt`,
                  day.is_missing_checkin && 'tanpa absen masuk', day.is_missing_checkout && 'tanpa absen pulang'].filter(Boolean).join(', ')}
              </p>
            )}
            {slot('Jam masuk', day.check_in, day.check_in_source, inMode, setInMode, inTime, setInTime)}
            {slot('Jam pulang', day.check_out, day.check_out_source, outMode, setOutMode, outTime, setOutTime)}
            {wraps && <p style={{ fontSize: '0.78rem', color: 'var(--ink-3)', margin: '-0.3rem 0 0.6rem' }}>Jam pulang lebih awal dari jam masuk — dihitung hari berikutnya (shift malam).</p>}
            <p style={{ fontSize: '0.76rem', color: 'var(--ink-4)', margin: '0 0 0.6rem' }}>
              <em>Kosongkan</em> menghapus jam dan tidak akan terisi lagi dari mesin. <em>Kembali ke mesin</em> memakai lagi absen mesin di bawah.
              Setelah disimpan, terlambat / pulang awal / poin dihitung ulang dari jam baru.
            </p>

            <details style={{ fontSize: '0.8rem', marginBottom: '0.6rem' }} open={hasMachine}>
              <summary>Absen mesin hari ini ({day.punches.length})</summary>
              {hasMachine ? (
                <ul style={{ margin: '0.3rem 0 0 1rem', padding: 0 }}>
                  {day.punches.map((p, i) => (
                    <li key={i}>{wibClock(p.at)} <span className="bf-src">{SOURCE_LABEL[p.source] || p.source}</span>
                      {p.hint && <span style={{ color: 'var(--ink-4)' }}> · {p.hint === 'check_in' ? 'masuk' : 'pulang'}</span>}</li>
                  ))}
                </ul>
              ) : <p style={{ color: 'var(--ink-4)', margin: '0.3rem 0 0' }}>Tidak ada.</p>}
            </details>

            <label style={{ display: 'block', fontSize: '0.82rem', marginBottom: '1rem' }}>
              Alasan / sumber data (wajib)
              <input type="text" value={note} onChange={(e) => setNote(e.target.value)} placeholder="mis. mesin absen error, sesuai rekap manual" style={{ display: 'block', width: '100%', marginTop: 4 }} />
            </label>
          </>
        )}
        <div style={{ display: 'flex', gap: '0.5rem', justifyContent: 'space-between', flexWrap: 'wrap' }}>
          <div>{current && <button type="button" className="btn btn-secondary" onClick={onRemove}>Batalkan perubahan jam</button>}</div>
          <div style={{ display: 'flex', gap: '0.5rem' }}>
            <button type="button" className="btn btn-secondary" onClick={onClose}>Tutup</button>
            <button type="button" className="btn btn-primary" disabled={!valid}
              onClick={() => onSave({ check_in_mode: inMode, check_in: inMode === 'set' ? inTime : '', check_out_mode: outMode, check_out: outMode === 'set' ? outTime : '', note: note.trim() })}>
              Tambahkan ke perubahan
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}

function PreviewModal({ result, applied, busy, error, onApply, onClose, payrollPeriods }) {
  const touched = result.employees.filter((e) => e.touched);
  const others = result.employees.filter((e) => !e.touched && e.score_before !== e.score_after);
  const generated = payrollPeriods.filter((p) => p.lines > 0);
  const row = (e) => (
    <tr key={e.employee_id}>
      <td>{e.full_name}<br /><small style={{ color: 'var(--ink-4)' }}>{e.employee_code} · {e.branch_name}</small></td>
      <td style={{ fontVariantNumeric: 'tabular-nums', whiteSpace: 'nowrap' }}>
        <span style={{ color: 'var(--ink-4)' }}>{e.score_before} ({e.grade_before || '-'})</span>
        <span style={{ margin: '0 0.4rem', color: 'var(--ink-4)' }}>→</span>
        <strong>{e.score_after} ({e.grade_after || '-'})</strong>
        {e.score_after !== e.score_before && (
          <span style={{ marginLeft: 6, fontWeight: 600, color: e.score_after > e.score_before ? 'var(--ok)' : 'var(--danger)' }}>
            {e.score_after > e.score_before ? '▲ +' : '▼ '}{e.score_after - e.score_before}
          </span>
        )}
      </td>
    </tr>
  );
  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="bf-pv-title">
      <div className="card modal-card bf-modal">
        <h2 id="bf-pv-title">{applied ? 'Tersimpan' : 'Pratinjau'} — {fmtMonth(result.month)}</h2>
        {!applied && <p style={{ fontSize: '0.84rem', color: 'var(--ink-3)' }}>Belum ada yang disimpan. Ini hasil persis jika Anda menekan Simpan.</p>}
        <div className="bf-tiles">
          <div><b>{result.present}</b><small>hari Hadir</small></div>
          <div><b>{result.absent}</b><small>hari Alpa</small></div>
          <div><b>{result.leave}</b><small>hari Libur</small></div>
          <div><b>{result.cleared}</b><small>dikembalikan otomatis</small></div>
          <div><b>{result.times}</b><small>jam diubah</small></div>
          <div><b>{result.overrides_set + result.overrides_cleared}</b><small>skor tetap diubah</small></div>
          <div><b>{result.skipped.length}</b><small>dilewati</small></div>
        </div>

        {generated.length > 0 && (
          <div className="error-msg" style={{ marginBottom: '0.75rem' }}>
            Penggajian yang mencakup bulan ini sudah dibuat:{' '}
            {generated.map((p) => `${fmtMonth(p.month)} (${PERIOD_STATUS[p.status] || p.status})`).join(', ')}.
            Baris gaji membekukan grade &amp; potongan saat dibuat — buat ulang baris pada periode yang masih terbuka agar
            perubahan ini ikut; periode yang sudah ditutup/dibayar tidak berubah.
          </div>
        )}

        <h3 style={{ fontSize: '0.92rem', margin: '0.5rem 0' }}>Skor karyawan yang Anda ubah</h3>
        {touched.length === 0 ? <p style={{ fontSize: '0.84rem', color: 'var(--ink-4)' }}>—</p> : (
          <table><thead><tr><th>Karyawan</th><th>Skor (grade)</th></tr></thead><tbody>{touched.map(row)}</tbody></table>
        )}
        {others.length > 0 && (
          <>
            <h3 style={{ fontSize: '0.92rem', margin: '1rem 0 0.25rem' }}>Ikut berubah karena bulan dievaluasi ulang ({others.length})</h3>
            <p style={{ fontSize: '0.8rem', color: 'var(--ink-4)', margin: '0 0 0.4rem' }}>
              Karyawan lain yang skornya tersimpan basi — sama dengan menekan Evaluasi ulang bulan ini.
            </p>
            <table><thead><tr><th>Karyawan</th><th>Skor (grade)</th></tr></thead><tbody>{others.map(row)}</tbody></table>
          </>
        )}
        {result.skipped.length > 0 && (
          <>
            <h3 style={{ fontSize: '0.92rem', margin: '1rem 0 0.4rem' }}>Dilewati</h3>
            <table>
              <thead><tr><th>Karyawan</th><th>Tanggal</th><th>Isian</th><th>Alasan</th></tr></thead>
              <tbody>
                {result.skipped.slice(0, 200).map((s, i) => (
                  <tr key={i}><td>{s.full_name || s.employee_id}</td><td>{s.date ? fmtDay(s.date) : '—'}</td><td>{SET_LABEL[s.set] || s.set}</td><td>{s.reason}</td></tr>
                ))}
              </tbody>
            </table>
            {result.skipped.length > 200 && <p style={{ fontSize: '0.8rem', color: 'var(--ink-4)' }}>… dan {result.skipped.length - 200} lainnya.</p>}
          </>
        )}
        {error && <div className="error-msg" style={{ marginTop: '0.75rem' }}>{error}</div>}
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '0.5rem', marginTop: '1rem' }}>
          <button type="button" className="btn btn-secondary" onClick={onClose} disabled={busy}>{applied ? 'Tutup' : 'Kembali'}</button>
          {!applied && <button type="button" className="btn btn-primary" onClick={onApply} disabled={busy}>{busy ? 'Menyimpan…' : 'Simpan'}</button>}
        </div>
      </div>
    </div>
  );
}

export default function BackfillHistory() {
  const [month, setMonth] = useState(() => prevMonth(monthWIB()));
  const [branchId, setBranchId] = useState('');
  const [branches, setBranches] = useState([]);
  const [search, setSearch] = useState('');
  const q = useDebounced(search);
  const [data, setData] = useState(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const [brush, setBrush] = useState('present');
  const [leaveTypeId, setLeaveTypeId] = useState('');
  const [pending, setPending] = useState({});     // "empId|date" → set
  const [overrides, setOverrides] = useState({}); // empId → { score|null, note }
  const [editing, setEditing] = useState(null);   // employee whose score is being set
  const [times, setTimes] = useState({});         // "empId|date" → time change
  const [timing, setTiming] = useState(null);     // { emp, date } in the time editor

  const [preview, setPreview] = useState(null);
  const [applied, setApplied] = useState(false);
  const [busy, setBusy] = useState(false);
  const [previewError, setPreviewError] = useState('');

  const pendingCount = Object.keys(pending).length + Object.keys(overrides).length + Object.keys(times).length;
  const discardAll = () => { setPending({}); setOverrides({}); setTimes({}); };

  useEffect(() => {
    getBranches().then((r) => setBranches(r.data || [])).catch(() => {});
  }, []);

  const load = useCallback(async () => {
    setLoading(true); setError('');
    try {
      const r = await getBackfillMonth({ month, branch_id: branchId || undefined, q: q || undefined });
      setData(r.data);
      setLeaveTypeId((cur) => cur || (r.data.leave_types.find((t) => t.uses_quota) || r.data.leave_types[0])?.id || '');
    } catch (e) {
      setError(errMsg(e, 'Gagal memuat data historis.'));
    } finally {
      setLoading(false);
    }
  }, [month, branchId, q]);

  useEffect(() => { load(); }, [load]);

  const discardOk = () => pendingCount === 0 || window.confirm('Perubahan yang belum disimpan akan dibuang. Lanjutkan?');
  const changeMonth = (m) => {
    if (!m || m === month || !discardOk()) return;
    discardAll(); setMonth(m);
  };

  // ── painting ──
  const paintMode = useRef(null); // { set, erase } for the drag in progress
  useEffect(() => {
    const up = () => { paintMode.current = null; };
    window.addEventListener('mouseup', up);
    return () => window.removeEventListener('mouseup', up);
  }, []);

  const paint = (empId, date, kind, mode) => {
    if (!EDITABLE.has(kind)) return;
    const key = `${empId}|${date}`;
    // A painted day replaces a queued time change on it (one or the other).
    if (!mode.erase) setTimes((t) => { if (!t[key]) return t; const n = { ...t }; delete n[key]; return n; });
    setPending((p) => {
      const next = { ...p };
      if (mode.erase || !changes(kind, mode.set)) delete next[key];
      else next[key] = mode.set;
      return next;
    });
  };
  const openTime = (emp, date, kind) => { if (TIMEABLE.has(kind)) setTiming({ emp, date }); };
  const startPaint = (empId, date, kind) => {
    if (!EDITABLE.has(kind)) return;
    const mode = { set: brush, erase: pending[`${empId}|${date}`] === brush };
    paintMode.current = mode;
    paint(empId, date, kind, mode);
  };

  const fillPresent = (emps) => {
    setPending((p) => {
      const next = { ...p };
      for (const e of emps) {
        e.days.forEach((k, i) => {
          if (FILLABLE.has(k)) next[`${e.id}|${data.days[i].date}`] = 'present';
        });
      }
      return next;
    });
  };

  const needsLeaveType = Object.values(pending).includes('leave');
  const body = () => ({
    month,
    leave_type_id: needsLeaveType ? leaveTypeId : undefined,
    days: Object.entries(pending).map(([k, set]) => {
      const [employee_id, date] = k.split('|');
      return { employee_id, date, set };
    }),
    overrides: Object.entries(overrides).map(([employee_id, o]) => ({ employee_id, score: o.score, note: o.note })),
    times: Object.entries(times).map(([k, t]) => {
      const [employee_id, date] = k.split('|');
      return { employee_id, date, ...t };
    }),
  });

  const runPreview = async () => {
    setBusy(true); setPreviewError(''); setApplied(false);
    try {
      const r = await previewBackfill(body());
      setPreview(r.data);
    } catch (e) {
      setError(errMsg(e, 'Gagal membuat pratinjau.'));
    } finally {
      setBusy(false);
    }
  };
  const runApply = async () => {
    setBusy(true); setPreviewError('');
    try {
      const r = await applyBackfill(body());
      setPreview(r.data); setApplied(true);
      discardAll();
      load();
    } catch (e) {
      setPreviewError(errMsg(e, 'Gagal menyimpan. Tidak ada yang berubah.'));
    } finally {
      setBusy(false);
    }
  };

  const currentMonth = monthWIB();
  const canOverride = month < currentMonth;
  const employees = useMemo(() => data?.employees || [], [data]);
  const multiBranch = useMemo(() => new Set(employees.map((e) => e.branch_name)).size > 1, [employees]);

  return (
    <div>
      <div className="page-header"><h1>Data Historis Karyawan</h1></div>
      <div className="bf-notice">
        <strong>Khusus superuser.</strong> Sebelum sistem absensi dipakai, setiap hari tanpa absen tercatat <strong>Alpa</strong>,
        sehingga skor kinerja jatuh ke 0 dan grade ke tingkat terbawah. Isi di sini apa yang sebenarnya terjadi: warnai hari
        dengan <strong>Hadir</strong>, <strong>Alpa</strong>, atau <strong>Libur</strong>, atau tetapkan skor bulan itu langsung bila
        hanya hasil akhirnya yang diketahui. Hari dengan data asli (ada absen, libur tercatat, koreksi manual) terkunci untuk
        kuas tersebut. Untuk kontrol halus, pilih <strong>Ubah Jam</strong> lalu klik hari mana pun yang sudah lewat (kecuali
        libur) untuk menetapkan jam masuk / pulang secara manual — juga pada hari yang sudah ada absen mesinnya.
        Setelah disimpan, bulan itu dievaluasi ulang untuk semua karyawan. Setiap penyimpanan dicatat di log aktivitas.
      </div>

      <div className="bf-toolbar">
        <label>Bulan
          <input type="month" value={month} max={currentMonth} onChange={(e) => changeMonth(e.target.value)} />
        </label>
        <label>Cabang
          <select value={branchId} onChange={(e) => { if (discardOk()) { discardAll(); setBranchId(e.target.value); } }}>
            <option value="">Semua cabang</option>
            {branches.map((b) => <option key={b.id} value={b.id}>{b.name}</option>)}
          </select>
        </label>
        <SearchBox value={search} onChange={setSearch} placeholder="Cari nama atau kode karyawan…" />
      </div>

      <div className="bf-brushes" role="group" aria-label="Kuas pengisian">
        <span style={{ fontSize: '0.8rem', color: 'var(--ink-3)', marginRight: 4 }}>
          {brush === 'time' ? 'Klik satu hari untuk mengubah jam masuk / pulangnya:' : 'Klik atau seret di kotak hari untuk mengisi:'}
        </span>
        {BRUSHES.map((b) => (
          <button key={b.set} type="button" className="bf-brush" aria-pressed={brush === b.set} onClick={() => setBrush(b.set)}>
            <span className={`bf-cell p-${b.set}`} style={{ width: 20, height: 20, margin: 0 }} aria-hidden="true">{b.glyph}</span>{b.label}
          </button>
        ))}
        {brush === 'leave' && (
          <label style={{ fontSize: '0.8rem', display: 'inline-flex', gap: 6, alignItems: 'center', marginLeft: 6 }}>
            Jenis libur
            <select value={leaveTypeId} onChange={(e) => setLeaveTypeId(e.target.value)}>
              {(data?.leave_types || []).map((t) => <option key={t.id} value={t.id}>{t.name}{t.uses_quota ? ' (jatah bulanan)' : ''}</option>)}
            </select>
          </label>
        )}
        {employees.length > 0 && (
          <button type="button" className="btn btn-secondary" style={{ marginLeft: 'auto' }} onClick={() => fillPresent(employees)}>
            Isi semua Alpa &amp; kosong → Hadir ({employees.length} karyawan)
          </button>
        )}
      </div>

      {error && <div className="error-msg">{error}</div>}

      {!data ? (
        <div className="card" style={{ color: 'var(--ink-4)' }}>{loading ? 'Memuat…' : '—'}</div>
      ) : employees.length === 0 ? (
        <div className="card" style={{ color: 'var(--ink-4)' }}>Tidak ada karyawan aktif yang cocok.</div>
      ) : (
        <div className="bf-grid-wrap" aria-busy={loading}>
          <table className="bf-grid">
            <thead>
              <tr>
                <th className="bf-name">Karyawan</th>
                {data.days.map((d) => {
                  const wd = new Date(d.date + 'T00:00:00').getDay();
                  return (
                    <th key={d.date} className={`${d.holiday ? 'bf-hol' : ''} ${wd === 0 || wd === 6 ? 'bf-we' : ''}`} title={d.holiday || fmtDay(d.date)}>
                      <div>{Number(d.date.slice(8))}</div><div style={{ fontWeight: 400, fontSize: '0.68rem' }}>{WEEKDAY[wd]}</div>
                    </th>
                  );
                })}
                <th className="bf-score">Skor bulan ini</th>
              </tr>
            </thead>
            <tbody>
              {employees.map((e) => {
                const ov = overrides[e.id];
                const shownOverride = ov ? (ov.score === null ? null : ov) : e.override;
                return (
                  <tr key={e.id}>
                    <td className="bf-name">
                      <strong title={e.full_name}>{e.full_name}</strong>
                      <small>{e.employee_code}{multiBranch ? ` · ${e.branch_name}` : ''} · masuk {e.join_date}</small>
                      <div><button type="button" className="btn btn-secondary" onClick={() => fillPresent([e])}>Isi Hadir</button></div>
                    </td>
                    {e.days.map((kind, i) => {
                      const date = data.days[i].date;
                      const tm = times[`${e.id}|${date}`];
                      const p = tm ? 'time' : pending[`${e.id}|${date}`];
                      const timeMode = brush === 'time';
                      const editable = timeMode ? TIMEABLE.has(kind) : EDITABLE.has(kind);
                      const info = KIND[kind] || KIND.empty;
                      const pendText = tm
                        ? ` → jam akan diubah (${[tm.check_in_mode === 'set' && `masuk ${tm.check_in}`, tm.check_in_mode === 'clear' && 'masuk dikosongkan', tm.check_in_mode === 'device' && 'masuk dari mesin',
                            tm.check_out_mode === 'set' && `pulang ${tm.check_out}`, tm.check_out_mode === 'clear' && 'pulang dikosongkan', tm.check_out_mode === 'device' && 'pulang dari mesin'].filter(Boolean).join(', ')})`
                        : p ? ` → akan diisi ${SET_LABEL[p]}` : '';
                      const activate = timeMode ? () => openTime(e, date, kind) : () => startPaint(e.id, date, kind);
                      return (
                        <td key={date}>
                          <div
                            className={`bf-cell k-${kind}${editable ? (timeMode ? ' timeable' : ' edit') : ''}${p ? ` pend p-${p}` : ''}`}
                            title={`${fmtDay(date)} — ${info.title}${pendText}`}
                            role={editable ? 'button' : undefined}
                            tabIndex={editable ? 0 : undefined}
                            aria-label={editable ? `${e.full_name} ${fmtDay(date)}: ${info.title}${pendText}` : undefined}
                            onMouseDown={editable ? (ev) => { ev.preventDefault(); activate(); } : undefined}
                            onMouseEnter={editable && !timeMode ? () => paintMode.current && paint(e.id, date, kind, paintMode.current) : undefined}
                            onKeyDown={editable ? (ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); activate(); paintMode.current = null; } } : undefined}
                          >
                            {p ? PENDING_GLYPH[p] : info.glyph}
                          </div>
                        </td>
                      );
                    })}
                    <td className="bf-score">
                      <div style={{ fontVariantNumeric: 'tabular-nums' }}>
                        <strong>{shownOverride ? shownOverride.score : e.score}</strong>
                        <span style={{ color: 'var(--ink-4)' }}> · {e.grade || '-'}</span>
                        {shownOverride && <span className="badge" style={{ marginLeft: 6 }} title={shownOverride.note}>tetap{ov ? ' *' : ''}</span>}
                      </div>
                      {!shownOverride && e.points > 0 && <small style={{ color: 'var(--ink-4)' }}>{e.points} poin pelanggaran</small>}
                      {canOverride && (
                        <div><button type="button" className="btn btn-secondary" style={{ fontSize: '0.72rem', padding: '0.1rem 0.45rem', marginTop: 3 }}
                          onClick={() => setEditing(e)}>{shownOverride ? 'Ubah skor tetap' : 'Tetapkan skor'}</button></div>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      <div className="bf-legend" aria-label="Keterangan">
        {['empty', 'absent', 'backfill_present', 'backfill_absent', 'punch', 'manual', 'leave', 'closed', 'before_join'].map((k) => (
          <span key={k}><span className={`bf-cell k-${k}`} aria-hidden="true">{KIND[k].glyph}</span>{KIND[k].title}</span>
        ))}
        <span><span className="bf-cell pend p-present" aria-hidden="true">H</span>Belum disimpan</span>
        <span><span className="bf-cell pend p-time" aria-hidden="true">⏱</span>Jam akan diubah</span>
      </div>
      {!canOverride && <p style={{ fontSize: '0.8rem', color: 'var(--ink-4)' }}>Skor bulan berjalan tidak dapat ditetapkan — isi kehadirannya saja.</p>}

      {pendingCount > 0 && (
        <div className="bf-savebar">
          <span><strong>{pendingCount}</strong> perubahan belum disimpan</span>
          <div style={{ display: 'flex', gap: '0.5rem' }}>
            <button type="button" className="btn btn-secondary" onClick={discardAll} disabled={busy}>Buang</button>
            <button type="button" className="btn btn-primary" onClick={runPreview} disabled={busy || (needsLeaveType && !leaveTypeId)}>
              {busy ? 'Menghitung…' : 'Pratinjau'}
            </button>
          </div>
        </div>
      )}

      {editing && (
        <OverrideModal
          emp={editing}
          month={month}
          current={overrides[editing.id] ? (overrides[editing.id].score === null ? null : overrides[editing.id]) : editing.override}
          onClose={() => setEditing(null)}
          onSave={(o) => {
            setOverrides((cur) => {
              const next = { ...cur };
              // Removing an override that was never stored is just undoing the edit.
              if (o.score === null && !editing.override) delete next[editing.id];
              else next[editing.id] = o;
              return next;
            });
            setEditing(null);
          }}
        />
      )}
      {timing && (
        <TimeModal
          emp={timing.emp}
          date={timing.date}
          current={times[`${timing.emp.id}|${timing.date}`]}
          onClose={() => setTiming(null)}
          onRemove={() => {
            setTimes((t) => { const n = { ...t }; delete n[`${timing.emp.id}|${timing.date}`]; return n; });
            setTiming(null);
          }}
          onSave={(c) => {
            const key = `${timing.emp.id}|${timing.date}`;
            setTimes((t) => ({ ...t, [key]: c }));
            // One change per day: a queued paint on it is replaced.
            setPending((p) => { if (!p[key]) return p; const n = { ...p }; delete n[key]; return n; });
            setTiming(null);
          }}
        />
      )}
      {preview && (
        <PreviewModal
          result={preview}
          applied={applied}
          busy={busy}
          error={previewError}
          payrollPeriods={preview.payroll_periods || []}
          onApply={runApply}
          onClose={() => { setPreview(null); setApplied(false); setPreviewError(''); }}
        />
      )}
    </div>
  );
}

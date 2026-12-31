import { useEffect, useMemo, useState } from 'react';
import {
  getAttendanceCalendar, createBranchClosure, deleteBranchClosure,
  createPublicHoliday, deletePublicHoliday,
} from '../../api';
import { todayWIB } from '../../time';

// Kalender Operasional. Outlets open almost every day, so every day is a work
// day: no punch and no leave is Alpa — public holidays included. A day becomes
// free only when the branch is marked closed here ("Tutup"): attendance shows
// Tutup instead of Alpa, and a day off over it costs no allowance. Libur
// Nasional is kept for pay only (working a weekday holiday doubles the day's
// uang makan).

const WEEKDAYS = ['Sen', 'Sel', 'Rab', 'Kam', 'Jum', 'Sab', 'Min'];
const pad = (n) => String(n).padStart(2, '0');
const ymd = (y, m, d) => `${y}-${pad(m + 1)}-${pad(d)}`;
const monthLabel = (y, m) => new Date(y, m, 1).toLocaleDateString('id-ID', { month: 'long', year: 'numeric' });
const longDate = (s) => new Date(`${s}T00:00:00`).toLocaleDateString('id-ID', { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });

export default function OperatingCalendar({ branches }) {
  const today = todayWIB();
  const [cursor, setCursor] = useState(() => ({ y: Number(today.slice(0, 4)), m: Number(today.slice(5, 7)) - 1 }));
  const [branchFilter, setBranchFilter] = useState(''); // '' = every branch
  const [data, setData] = useState({ closures: [], holidays: [] });
  const [error, setError] = useState('');
  const [selected, setSelected] = useState(null); // 'YYYY-MM-DD'
  const [reloadKey, setReloadKey] = useState(0);

  const { y, m } = cursor;
  const daysInMonth = new Date(y, m + 1, 0).getDate();
  const from = ymd(y, m, 1);
  const to = ymd(y, m, daysInMonth);

  useEffect(() => {
    let alive = true;
    getAttendanceCalendar(from, to)
      .then((r) => {
        if (!alive) return;
        setError('');
        setData({ closures: r.data?.closures || [], holidays: r.data?.holidays || [] });
      })
      .catch((e) => alive && setError(e.response?.data?.error || 'Gagal memuat kalender'));
    return () => { alive = false; };
  }, [from, to, reloadKey]);

  const byDate = useMemo(() => {
    const out = {};
    for (const c of data.closures) {
      // With a branch picked, show what closes that branch: its own and company-wide.
      if (branchFilter && c.branch_id && c.branch_id !== branchFilter) continue;
      (out[c.date] ||= { closures: [], holiday: null }).closures.push(c);
    }
    for (const h of data.holidays) (out[h.date] ||= { closures: [], holiday: null }).holiday = h;
    return out;
  }, [data, branchFilter]);

  const lead = (new Date(y, m, 1).getDay() + 6) % 7; // Monday first
  const cells = [...Array(lead).fill(null), ...Array.from({ length: daysInMonth }, (_, i) => i + 1)];
  const shift = (delta) => setCursor(({ y, m }) => {
    const d = new Date(y, m + delta, 1);
    return { y: d.getFullYear(), m: d.getMonth() };
  });
  const closedCount = Object.values(byDate).filter((d) => d.closures.length > 0).length;

  return (
    <div className="card" style={{ marginBottom: '1.5rem' }}>
      <h2 style={{ fontSize: '1.05rem', marginBottom: '0.35rem' }}>Kalender Operasional</h2>
      <p style={{ fontSize: '0.85rem', color: 'var(--ink-3)', marginBottom: '0.9rem', maxWidth: '62rem' }}>
        Setiap hari adalah hari kerja, termasuk hari libur nasional: karyawan yang tidak absen dan tidak libur dicatat <strong>Alpa</strong>.
        Tandai hari ketika cabang <strong>tutup</strong> — absensi hari itu menjadi <em>Tutup</em> (bukan Alpa) dan libur pada hari itu tidak memotong jatah.
        Libur nasional hanya dipakai untuk uang makan (masuk pada hari libur Senin–Jumat: uang makan 2×). Klik tanggal untuk mengubah.
      </p>

      <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.5rem', alignItems: 'center', marginBottom: '0.75rem' }}>
        <button className="btn btn-secondary btn-sm" onClick={() => shift(-1)} aria-label="Bulan sebelumnya">‹</button>
        <strong style={{ minWidth: '10rem', textAlign: 'center', textTransform: 'capitalize' }}>{monthLabel(y, m)}</strong>
        <button className="btn btn-secondary btn-sm" onClick={() => shift(1)} aria-label="Bulan berikutnya">›</button>
        <select value={branchFilter} onChange={(e) => setBranchFilter(e.target.value)} style={{ marginLeft: 'auto' }} aria-label="Cabang">
          <option value="">Semua cabang</option>
          {branches.map((b) => <option key={b.id} value={b.id}>{b.name}</option>)}
        </select>
        <span style={{ fontSize: '0.8rem', color: 'var(--ink-3)' }}>{closedCount} hari tutup</span>
      </div>
      {error && <div className="error-msg" style={{ marginBottom: '0.5rem' }}>{error}</div>}

      <div className="opcal-grid" role="grid" aria-label={`Kalender ${monthLabel(y, m)}`}>
        {WEEKDAYS.map((w) => <div key={w} className="opcal-head">{w}</div>)}
        {cells.map((d, i) => {
          if (d == null) return <div key={`e${i}`} />;
          const key = ymd(y, m, d);
          const info = byDate[key];
          const closed = info?.closures.length > 0;
          return (
            <button key={key} type="button"
              className={`opcal-day${closed ? ' is-closed' : ''}${key === today ? ' is-today' : ''}`}
              onClick={() => setSelected(key)}
              aria-label={`${longDate(key)}${closed ? ', tutup' : ''}${info?.holiday ? `, ${info.holiday.name}` : ''}`}>
              <span className="opcal-num">{d}</span>
              {info?.closures.map((c) => (
                <span key={c.id} className="opcal-tag closed" title={c.reason}>
                  Tutup · {c.branch_id ? c.branch_name : 'Semua'}
                </span>
              ))}
              {info?.holiday && <span className="opcal-tag holiday" title={info.holiday.name}>{info.holiday.name}</span>}
            </button>
          );
        })}
      </div>

      {selected && (
        <DayDialog date={selected} today={today} branches={branches} defaultBranch={branchFilter}
          info={byDate[selected] || { closures: [], holiday: null }}
          allClosures={data.closures.filter((c) => c.date === selected)}
          onClose={() => setSelected(null)} onChanged={() => setReloadKey((k) => k + 1)} />
      )}
    </div>
  );
}

function DayDialog({ date, today, branches, defaultBranch, info, allClosures, onClose, onChanged }) {
  const [scope, setScope] = useState(defaultBranch || ''); // '' = semua cabang
  const [reason, setReason] = useState('');
  const [holidayName, setHolidayName] = useState('');
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState('');
  const past = date < today;
  const allClosed = allClosures.some((c) => !c.branch_id);
  const closedBranchIds = new Set(allClosures.filter((c) => c.branch_id).map((c) => c.branch_id));
  const scopeTaken = allClosed || (scope !== '' && closedBranchIds.has(scope));

  const run = async (fn, confirmText) => {
    if (confirmText && !window.confirm(confirmText)) return;
    setBusy(true); setMsg('');
    try { await fn(); onChanged(); onClose(); }
    catch (e) { setMsg(e.response?.data?.error || 'Gagal menyimpan'); }
    finally { setBusy(false); }
  };
  const recalcNote = past ? '\n\nTanggal ini sudah lewat: absensi dan nilai kinerja periode itu dihitung ulang.' : '';

  const markClosed = () => run(
    () => createBranchClosure({ date, branch_id: scope || null, reason: reason.trim() }),
    past ? `Tandai ${scope ? branches.find((b) => b.id === scope)?.name : 'semua cabang'} tutup pada ${longDate(date)}? Alpa hari itu dihapus.${recalcNote}` : null,
  );
  const reopen = (c) => run(
    () => deleteBranchClosure(c.id),
    `Buka kembali ${c.branch_id ? c.branch_name : 'semua cabang'} pada ${longDate(date)}?${past ? ' Karyawan yang tidak absen hari itu menjadi Alpa.' : ''}${recalcNote}`,
  );

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="opcal-day-title"
      onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="card modal-card" style={{ maxWidth: 480 }}>
        <h2 id="opcal-day-title" style={{ textTransform: 'capitalize' }}>{longDate(date)}</h2>

        <h3 className="opcal-sub">Cabang tutup</h3>
        {allClosures.length === 0 ? (
          <p className="form-hint" style={{ marginTop: 0 }}>Semua cabang buka — hari kerja biasa.</p>
        ) : (
          <ul className="opcal-list">
            {allClosures.map((c) => (
              <li key={c.id}>
                <div>
                  <strong>{c.branch_id ? c.branch_name : 'Semua cabang'}</strong> — {c.reason}
                  {c.created_by && <span className="form-hint" style={{ display: 'inline', marginLeft: 6 }}>oleh {c.created_by}</span>}
                </div>
                <button className="btn btn-secondary btn-sm" disabled={busy} onClick={() => reopen(c)}>Buka kembali</button>
              </li>
            ))}
          </ul>
        )}

        {!allClosed && (
          <div style={{ display: 'grid', gap: '0.5rem', margin: '0.75rem 0 1rem' }}>
            <div style={{ display: 'flex', gap: '0.5rem' }}>
              <select value={scope} onChange={(e) => setScope(e.target.value)} aria-label="Cabang yang tutup" style={{ flex: '0 0 42%' }}>
                <option value="">Semua cabang</option>
                {branches.filter((b) => !closedBranchIds.has(b.id)).map((b) => <option key={b.id} value={b.id}>{b.name}</option>)}
              </select>
              <input value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Alasan, cth. renovasi, Idul Fitri" style={{ flex: 1 }} aria-label="Alasan tutup" />
            </div>
            <button className="btn btn-primary btn-sm" style={{ justifySelf: 'start' }}
              disabled={busy || !reason.trim() || scopeTaken} onClick={markClosed}>Tandai Tutup</button>
          </div>
        )}

        <h3 className="opcal-sub">Libur nasional</h3>
        {info.holiday ? (
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '0.5rem' }}>
            <span>{info.holiday.name}</span>
            <button className="btn btn-secondary btn-sm" disabled={busy}
              onClick={() => run(() => deletePublicHoliday(info.holiday.id), `Hapus libur nasional "${info.holiday.name}"?`)}>Hapus</button>
          </div>
        ) : (
          <div style={{ display: 'flex', gap: '0.5rem' }}>
            <input value={holidayName} onChange={(e) => setHolidayName(e.target.value)} placeholder="cth. Hari Raya Natal" style={{ flex: 1 }} aria-label="Nama libur nasional" />
            <button className="btn btn-secondary btn-sm" disabled={busy || !holidayName.trim()}
              onClick={() => run(() => createPublicHoliday({ date, name: holidayName.trim() }))}>Tambah</button>
          </div>
        )}
        <p className="form-hint">Tidak meliburkan karyawan — hanya menggandakan uang makan bagi yang masuk pada hari Senin–Jumat.</p>

        {msg && <div className="error-msg" style={{ marginTop: '0.5rem' }}>{msg}</div>}
        <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: '1rem' }}>
          <button className="btn btn-secondary" onClick={onClose}>Selesai</button>
        </div>
      </div>
    </div>
  );
}

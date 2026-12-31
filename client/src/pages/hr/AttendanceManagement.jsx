import { useEffect, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import {
  getAttendance, getBranches, getDivisions, getPositions, getShifts,
  createAttendanceStatusRequest,
} from '../../api';
import { fmtTime, todayWIB } from '../../time';
import { isBranchOperator, isSuperuser } from '../../roles';
import PersonAvatar from '../../components/PersonAvatar';
import AttendanceEditPanel from './AttendanceEditPanel';

// Manajemen Absensi — one place to see and change every employee's attendance:
// the dashboard's list and Koreksi Kehadiran's corrections on one screen. The
// table lists attendance records under the filters; the side panel
// (AttendanceEditPanel) changes any day of the selected employee, including a
// planned leave day the employee came in on.

const PAGE_SIZE = 50;

const GROUPS = [
  { key: '',          label: 'Semua',           countKey: 'all',       color: 'var(--ink)' },
  { key: 'review',    label: 'Perlu ditinjau',  countKey: 'review',    color: '#8a4b0f' },
  { key: 'present',   label: 'Hadir',           countKey: 'present',   color: '#1b5e20' },
  { key: 'late',      label: 'Terlambat',       countKey: 'late',      color: '#8a4b0f' },
  { key: 'absent',    label: 'Alpa',            countKey: 'absent',    color: '#b71c1c' },
  { key: 'leave',     label: 'Libur',           countKey: 'leave',     color: '#0d47a1' },
  { key: 'closed',    label: 'Tutup',           countKey: 'closed',    color: '#8e2a1f' },
  { key: 'corrected', label: 'Sudah dikoreksi', countKey: 'corrected', color: 'var(--ink-2)' },
];

const PENDING_LABEL = { present: 'Hadir', late: 'Terlambat', no_punch: 'Hadir Tanpa Absen', absent: 'Alpa', shift: 'Atur Shift' };
const SOURCE_LABEL = { fingerprint: 'Sidik Jari', manual: 'Manual' };

const addDays = (iso, n) => {
  const d = new Date(`${iso}T00:00:00Z`);
  d.setUTCDate(d.getUTCDate() + n);
  return d.toISOString().slice(0, 10);
};
const fmtShortDay = (iso) => new Date(`${iso}T00:00:00`).toLocaleDateString('id-ID', { weekday: 'short', day: 'numeric', month: 'short' });
const needsReview = (r) => r.status === 'absent' || r.is_late || r.is_early_leave || r.is_missing_checkout
  || r.is_missing_checkin || r.is_leave_punch || r.no_shift || !!r.pending_kind;

// The day's status, tagged only when it is not a plain Hadir.
function statusOf(r) {
  if (r.status === 'absent') return { label: 'Alpa', bg: '#fdecea', fg: '#b71c1c', line: '#ef9a9a' };
  if (r.status === 'leave') return r.is_leave_swap
    ? { label: 'Tukar Libur', bg: '#e0f2f1', fg: '#00695c', line: '#26a69a', dashed: true }
    : { label: 'Libur', bg: '#e3f2fd', fg: '#0d47a1', line: '#90caf9' };
  if (r.status === 'holiday') return { label: 'Libur Nasional', bg: '#f3e5f5', fg: '#6a1b9a', line: '#ce93d8' };
  if (r.status === 'closed') return { label: 'Cabang Tutup', bg: '#fdf1f0', fg: '#8e2a1f', line: '#f0c4bf' };
  if (r.served_shift_id) return { label: `Ganti Shift · ${r.served_shift_name || ''}`, bg: '#e7f4ea', fg: '#1b5e20', line: '#a5d6a7' };
  if (r.is_half_day) return { label: `Setengah Hari · ${r.half_day_type === 'late' ? 'Datang Siang' : 'Pulang Awal'}`, bg: '#fff4e5', fg: '#8a4b0f', line: '#f5c58a' };
  if (r.is_no_punch) return { label: 'Hadir Tanpa Absen', bg: '#ede7f6', fg: '#4527a0', line: '#c5b6e8' };
  if (r.is_late) return { label: `Terlambat ${r.late_minutes} mnt`, bg: '#fff4e5', fg: '#8a4b0f', line: '#f5c58a' };
  return null;
}

function flagsOf(r) {
  const warn = (t) => ({ t, bg: '#fff4e5', fg: '#8a4b0f' });
  const info = (t) => ({ t, bg: '#f1f3f5', fg: '#4a505e' });
  const f = [];
  if (r.pending_kind) f.push({ t: `Menunggu persetujuan: ${PENDING_LABEL[r.pending_kind] || r.pending_kind}`, bg: '#fff8e1', fg: '#6d4c00' });
  if (r.is_early_leave && !r.is_half_day) f.push(warn(`Pulang awal ${r.early_leave_minutes} mnt`));
  if (r.is_missing_checkin) f.push(warn('Tidak absen masuk'));
  if (r.is_missing_checkout) f.push(warn('Tidak absen pulang'));
  if (r.is_leave_punch) f.push(warn('Ada absen di hari libur'));
  if (r.no_shift) f.push(warn('Tanpa shift'));
  if (r.is_remote && r.clock_in_branch_name) f.push(info(`Absen di ${r.clock_in_branch_name}`));
  if (r.served_shift_id && r.rostered_shift_name) f.push(info(`Jadwal: ${r.rostered_shift_name}`));
  if (r.half_day_lost_minutes) f.push(info(`${(r.half_day_lost_minutes / 60).toLocaleString('id-ID', { maximumFractionDigits: 1 })} jam dipotong`));
  return f;
}

export default function AttendanceManagement() {
  const operator = isBranchOperator();
  const today = todayWIB();

  const [dateFrom, setDateFrom] = useState(today);
  const [dateTo, setDateTo] = useState(today);
  const [search, setSearch] = useState('');
  const [query, setQuery] = useState('');          // debounced search
  const [branchId, setBranchId] = useState('');
  const [divisionId, setDivisionId] = useState('');
  const [positionId, setPositionId] = useState('');
  const [shift, setShift] = useState('');
  const [location, setLocation] = useState('');
  const [source, setSource] = useState('');
  const [group, setGroup] = useState('');
  const [page, setPage] = useState(1);

  const [branches, setBranches] = useState([]);
  const [divisions, setDivisions] = useState([]);
  const [positions, setPositions] = useState([]);
  const [shiftNames, setShiftNames] = useState([]);

  const [rows, setRows] = useState([]);
  const [total, setTotal] = useState(0);
  const [counts, setCounts] = useState({});
  const [loading, setLoading] = useState(false);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  const [sel, setSel] = useState(null);            // { employee, date }
  const [checked, setChecked] = useState({});      // record id → row
  const [bulkReason, setBulkReason] = useState('');
  const [bulkBusy, setBulkBusy] = useState(false);
  const reqSeq = useRef(0);

  // Reference lists; a branch operator cannot read some of them, and then
  // the filter simply has nothing to offer.
  useEffect(() => {
    getBranches().then(r => setBranches(r.data || [])).catch(() => {});
    if (operator) return;
    getDivisions().then(r => setDivisions(r.data || [])).catch(() => {});
    getPositions().then(r => setPositions((r.data || []).filter(p => p.is_active !== false))).catch(() => {});
    getShifts().then(r => {
      const list = r.data?.data || r.data || [];
      setShiftNames([...new Set(list.filter(s => s.is_active !== false).map(s => s.name))].sort());
    }).catch(() => {});
  }, [operator]);

  useEffect(() => {
    const t = setTimeout(() => setQuery(search.trim()), 300);
    return () => clearTimeout(t);
  }, [search]);

  const params = useMemo(() => {
    const p = { date_from: dateFrom, date_to: dateTo, page, page_size: PAGE_SIZE, with_counts: 'true' };
    if (query) p.search = query;
    if (branchId) p.branch_id = branchId;
    if (divisionId) p.division_id = divisionId;
    if (positionId) p.position_id = positionId;
    if (shift) p.shift = shift;
    if (location) p.location = location;
    if (source === 'none') p.no_punch = 'true';
    else if (source) p.source = source;
    if (group) p.group = group;
    return p;
  }, [dateFrom, dateTo, page, query, branchId, divisionId, positionId, shift, location, source, group]);

  const load = () => {
    const seq = ++reqSeq.current;
    setLoading(true); setErr('');
    getAttendance(params)
      .then(r => {
        if (seq !== reqSeq.current) return;
        setRows(r.data?.data || []);
        setTotal(r.data?.total || 0);
        setCounts(r.data?.counts || {});
      })
      .catch(() => { if (seq === reqSeq.current) setErr('Gagal memuat data kehadiran.'); })
      .finally(() => { if (seq === reqSeq.current) setLoading(false); });
  };
  // eslint-disable-next-line react-hooks/exhaustive-deps, react-hooks/set-state-in-effect -- reload whenever the filters change
  useEffect(() => { load(); }, [params]);

  // Any filter change returns to the first page and drops the selection.
  const filter = (setter) => (v) => { setter(v); setPage(1); setChecked({}); };
  const resetFilters = () => {
    setSearch(''); setBranchId(''); setDivisionId(''); setPositionId(''); setShift('');
    setLocation(''); setSource(''); setGroup(''); setPage(1); setChecked({});
  };
  const preset = (from, to) => { setDateFrom(from); setDateTo(to); setPage(1); setChecked({}); };
  const presets = [
    { label: 'Hari ini', from: today, to: today },
    { label: 'Kemarin', from: addDays(today, -1), to: addDays(today, -1) },
    { label: '7 hari', from: addDays(today, -6), to: today },
    { label: 'Bulan ini', from: `${today.slice(0, 8)}01`, to: today },
  ];

  const open = (r) => setSel({
    employee: {
      id: r.employee_id, full_name: r.full_name, employee_code: r.employee_code,
      face_photo_path: r.face_photo_path, photo_path: r.photo_path,
      branch_name: r.branch_name, division_name: r.division_name, position_name: r.position_name,
    },
    date: r.date,
  });

  const checkedRows = Object.values(checked);
  const allChecked = rows.length > 0 && rows.every(r => checked[r.id]);
  const toggle = (r) => setChecked(c => { const n = { ...c }; if (n[r.id]) delete n[r.id]; else n[r.id] = r; return n; });
  const toggleAll = () => setChecked(allChecked ? {} : Object.fromEntries(rows.map(r => [r.id, r])));

  // Bulk: one status request per day (applied at once for the superuser).
  // Days the server refuses (leave, half day, ganti shift) are reported.
  const bulk = async (kind) => {
    if (!bulkReason.trim()) { setErr('Isi alasan untuk perubahan massal.'); return; }
    setBulkBusy(true); setErr(''); setMsg('');
    let ok = 0;
    const skipped = [];
    for (const r of checkedRows) {
      if (kind === 'present' && !r.shift_start) { skipped.push(`${r.full_name} (tanpa shift)`); continue; }
      try {
        const payload = { employee_id: r.employee_id, date: r.date, kind, reason: bulkReason.trim() };
        if (kind === 'present') { payload.check_in = r.shift_start; payload.check_out = r.shift_end; }
        await createAttendanceStatusRequest(payload);
        ok++;
      } catch (e) {
        skipped.push(`${r.full_name} (${e?.response?.data?.error || 'gagal'})`);
      }
    }
    const what = kind === 'present' ? 'Hadir sesuai shift' : 'Alpa';
    setMsg(`${ok} hari ${isSuperuser() ? 'diubah ke' : 'diajukan sebagai'} ${what}.` + (skipped.length ? ` Dilewati: ${skipped.join('; ')}.` : ''));
    setChecked({}); setBulkReason(''); setBulkBusy(false);
    load();
  };

  const pageCount = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const divisionOptions = divisions.filter(d => !branchId || d.branch_id === branchId);
  const selKey = sel ? `${sel.employee.id}|${sel.date}` : '';

  return (
    <>
      <div className="page-header">
        <div>
          <h1>Manajemen Absensi</h1>
          <p style={{ margin: '0.25rem 0 0', fontSize: '0.85rem', color: 'var(--ink-2)', maxWidth: 760 }}>
            Satu tempat untuk melihat dan mengubah kehadiran semua karyawan — termasuk hari Libur, Alpa, dan hari yang sudah punya data absen.
          </p>
        </div>
        {!operator && (
          <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap' }}>
            <Link to="/hr/attendance/import" className="btn btn-secondary">Impor Sidik Jari</Link>
            <Link to="/hr/attendance/settings" className="btn btn-secondary">Pengaturan</Link>
          </div>
        )}
      </div>

      <div className="card" style={{ marginBottom: '0.9rem', display: 'flex', flexDirection: 'column', gap: '0.75rem', padding: '1rem 1.1rem' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.6rem', alignItems: 'flex-end' }}>
          <label style={filterLabel}>Dari
            <input type="date" value={dateFrom} max={dateTo} onChange={e => e.target.value && preset(e.target.value, dateTo)} />
          </label>
          <label style={filterLabel}>Sampai
            <input type="date" value={dateTo} min={dateFrom} max={today} onChange={e => e.target.value && preset(dateFrom, e.target.value)} />
          </label>
          <div style={{ display: 'flex', gap: '0.25rem', flexWrap: 'wrap' }}>
            {presets.map(p => (
              <button key={p.label} type="button" onClick={() => preset(p.from, p.to)}
                className={`btn btn-sm ${dateFrom === p.from && dateTo === p.to ? 'btn-primary' : 'btn-secondary'}`}>{p.label}</button>
            ))}
          </div>
          <label style={{ ...filterLabel, flex: '1 1 220px' }}>Cari karyawan
            <input type="search" value={search} onChange={e => { setSearch(e.target.value); setPage(1); }} placeholder="Nama atau kode" />
          </label>
        </div>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.6rem', alignItems: 'flex-end' }}>
          {!operator && (
            <label style={filterLabel}>Cabang
              <select value={branchId} onChange={e => { filter(setBranchId)(e.target.value); setDivisionId(''); }}>
                <option value="">Semua cabang</option>
                {branches.map(b => <option key={b.id} value={b.id}>{b.name}</option>)}
              </select>
            </label>
          )}
          {divisions.length > 0 && (
            <label style={filterLabel}>Divisi
              <select value={divisionId} onChange={e => filter(setDivisionId)(e.target.value)}>
                <option value="">Semua divisi</option>
                <option value="none">Tanpa divisi</option>
                {divisionOptions.map(d => <option key={d.id} value={d.id}>{branchId ? d.name : `${d.name} — ${d.branch_name}`}</option>)}
              </select>
            </label>
          )}
          {positions.length > 0 && (
            <label style={filterLabel}>Jabatan
              <select value={positionId} onChange={e => filter(setPositionId)(e.target.value)}>
                <option value="">Semua jabatan</option>
                {positions.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
            </label>
          )}
          <label style={filterLabel}>Shift
            <select value={shift} onChange={e => filter(setShift)(e.target.value)}>
              <option value="">Semua shift</option>
              {shiftNames.map(n => <option key={n} value={n}>{n}</option>)}
              <option value="none">Tanpa shift</option>
            </select>
          </label>
          <label style={filterLabel}>Lokasi absen
            <select value={location} onChange={e => filter(setLocation)(e.target.value)}>
              <option value="">Semua lokasi</option>
              <option value="home">Di cabang sendiri</option>
              <option value="remote">Di cabang lain</option>
            </select>
          </label>
          <label style={filterLabel}>Sumber
            <select value={source} onChange={e => filter(setSource)(e.target.value)}>
              <option value="">Semua sumber</option>
              <option value="face">Wajah</option>
              <option value="fingerprint">Sidik Jari</option>
              <option value="manual">Manual</option>
              <option value="none">Tanpa absen</option>
            </select>
          </label>
          <button type="button" className="btn btn-sm btn-secondary" onClick={resetFilters}>Reset filter</button>
        </div>
        <div role="group" aria-label="Status" style={{ display: 'flex', flexWrap: 'wrap', gap: '0.35rem', borderTop: '1px solid var(--line-soft)', paddingTop: '0.75rem' }}>
          {GROUPS.map(g => {
            const on = group === g.key;
            return (
              <button key={g.key} type="button" aria-pressed={on} onClick={() => filter(setGroup)(g.key)}
                style={{ display: 'inline-flex', alignItems: 'center', gap: '0.4rem', padding: '0.3rem 0.75rem', borderRadius: 20, fontSize: '0.82rem', cursor: 'pointer', border: `2px solid ${on ? g.color : 'var(--line)'}`, background: on ? 'var(--surface-2)' : 'var(--surface)', color: on ? g.color : 'var(--ink-2)', fontWeight: on ? 700 : 500 }}>
                {g.label}
                <span style={{ background: on ? g.color : '#8a919e', color: '#fff', borderRadius: 10, padding: '0 0.45rem', fontSize: '0.7rem', fontWeight: 700 }}>{counts[g.countKey] ?? 0}</span>
              </button>
            );
          })}
        </div>
      </div>

      {msg && <div role="status" style={{ ...banner, background: '#e7f4ea', color: '#1b5e20' }}>{msg}<button type="button" onClick={() => setMsg('')} aria-label="Tutup pesan" style={closeX}>×</button></div>}
      {err && <div role="alert" style={{ ...banner, background: '#fdecea', color: '#b71c1c' }}>{err}<button type="button" onClick={() => setErr('')} aria-label="Tutup pesan" style={closeX}>×</button></div>}

      <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.9rem', alignItems: 'flex-start' }}>
        <div style={{ flex: '999 1 640px', minWidth: 0, display: 'flex', flexDirection: 'column', gap: '0.6rem' }}>
          {checkedRows.length > 0 && (
            <div style={{ background: 'var(--ink)', color: '#fff', borderRadius: 10, padding: '0.6rem 0.85rem', display: 'flex', flexWrap: 'wrap', gap: '0.6rem', alignItems: 'center', fontSize: '0.85rem' }}>
              <strong>{checkedRows.length} dipilih</strong>
              <input value={bulkReason} onChange={e => setBulkReason(e.target.value)} aria-label="Alasan perubahan massal"
                placeholder="Alasan (wajib)" style={{ flex: '1 1 220px' }} />
              <button type="button" className="btn btn-sm btn-primary" disabled={bulkBusy} onClick={() => bulk('present')}>Hadir sesuai shift</button>
              <button type="button" className="btn btn-sm btn-secondary" disabled={bulkBusy} onClick={() => bulk('absent')}>Tandai Alpa</button>
              <button type="button" disabled={bulkBusy} onClick={() => setChecked({})} style={{ border: 'none', background: 'none', color: '#c3c7d4', cursor: 'pointer', fontSize: '0.8rem' }}>Batal pilih</button>
            </div>
          )}

          <div className="card" style={{ padding: 0, overflowX: 'auto' }}>
            <table style={{ width: '100%', minWidth: 900, borderCollapse: 'collapse', fontSize: '0.84rem' }}>
              <thead>
                <tr style={{ background: 'var(--surface-2)', textAlign: 'left' }}>
                  <th style={{ ...th, width: '4%' }}><input type="checkbox" aria-label="Pilih semua di halaman ini" checked={allChecked} onChange={toggleAll} /></th>
                  <th style={{ ...th, width: '24%' }}>Karyawan</th>
                  <th style={{ ...th, width: '14%' }}>Cabang · Divisi</th>
                  <th style={{ ...th, width: '11%' }}>Jabatan</th>
                  <th style={{ ...th, width: '10%' }}>Shift</th>
                  <th style={{ ...th, width: '8%' }}>Masuk</th>
                  <th style={{ ...th, width: '8%' }}>Pulang</th>
                  <th style={{ ...th, width: '21%' }}>Status</th>
                </tr>
              </thead>
              <tbody>
                {loading && rows.length === 0 ? (
                  <tr><td colSpan={8} style={{ textAlign: 'center', padding: '2rem', color: 'var(--ink-3)' }}>Memuat…</td></tr>
                ) : rows.length === 0 ? (
                  <tr><td colSpan={8} style={{ textAlign: 'center', padding: '2rem', color: 'var(--ink-3)' }}>Tidak ada data kehadiran untuk filter ini.</td></tr>
                ) : rows.map(r => {
                  const st = statusOf(r);
                  const flags = flagsOf(r);
                  const selected = selKey === `${r.employee_id}|${r.date}`;
                  const shiftName = r.served_shift_name ? `${r.served_shift_name} (ganti)` : r.rostered_shift_name;
                  return (
                    <tr key={r.id} style={{ borderTop: '1px solid var(--line-soft)', background: selected ? 'var(--accent-soft)' : undefined, opacity: loading ? 0.6 : 1 }}>
                      <td style={{ ...td, boxShadow: needsReview(r) ? 'inset 3px 0 0 #e8a33d' : undefined }}>
                        <input type="checkbox" aria-label={`Pilih ${r.full_name} ${r.date}`} checked={!!checked[r.id]} onChange={() => toggle(r)} />
                      </td>
                      <td style={td}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '0.55rem' }}>
                          <PersonAvatar name={r.full_name} facePhotoPath={r.face_photo_path} photoPath={r.photo_path} size={36} />
                          <div style={{ minWidth: 0 }}>
                            <button type="button" onClick={() => open(r)}
                              style={{ border: 'none', background: 'none', padding: 0, textAlign: 'left', color: 'var(--ink)', fontWeight: 600, cursor: 'pointer', fontSize: '0.86rem' }}>
                              {r.full_name}
                            </button>
                            <div style={{ fontSize: '0.72rem', color: 'var(--ink-3)', fontFamily: 'var(--mono, monospace)' }}>{r.employee_code} · {fmtShortDay(r.date)}</div>
                          </div>
                        </div>
                      </td>
                      <td style={td}><div>{r.branch_name}</div>{r.division_name && <div style={sub}>{r.division_name}</div>}</td>
                      <td style={td}>{r.position_name}</td>
                      <td style={td}>
                        {shiftName ? <div>{shiftName}</div> : <span style={{ color: 'var(--ink-3)' }}>—</span>}
                        {r.shift_start && !r.served_shift_name && <div style={sub}>{r.shift_start}–{r.shift_end}</div>}
                      </td>
                      <td style={td}><Time ts={r.check_in} src={r.check_in_source} /></td>
                      <td style={td}><Time ts={r.check_out} src={r.check_out_source} /></td>
                      <td style={td}>
                        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: '0.5rem' }}>
                          {st ? (
                            <span style={{ padding: '0.1rem 0.5rem', borderRadius: 4, fontSize: '0.76rem', fontWeight: 700, background: st.bg, color: st.fg, border: `1px ${st.dashed ? 'dashed' : 'solid'} ${st.line}` }}>{st.label}</span>
                          ) : <span />}
                          <button type="button" onClick={() => open(r)} aria-label={`Ubah kehadiran ${r.full_name} ${r.date}`}
                            className={`btn btn-sm ${selected ? 'btn-primary' : 'btn-secondary'}`}>Ubah</button>
                        </div>
                        {flags.length > 0 && (
                          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4, marginTop: 5 }}>
                            {flags.map((f, i) => <span key={i} style={{ fontSize: '0.7rem', fontWeight: 600, padding: '0.05rem 0.4rem', borderRadius: 4, background: f.bg, color: f.fg }}>{f.t}</span>)}
                          </div>
                        )}
                        {r.note && <div style={{ ...sub, marginTop: 4 }} title={r.note}>Catatan: {r.note.length > 60 ? `${r.note.slice(0, 60)}…` : r.note}</div>}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '0.75rem', flexWrap: 'wrap', fontSize: '0.8rem', color: 'var(--ink-3)' }}>
            <span>{total > 0 ? `Menampilkan ${(page - 1) * PAGE_SIZE + 1}–${Math.min(page * PAGE_SIZE, total)} dari ${total} data` : ''} · garis kiri jingga = perlu ditinjau</span>
            {pageCount > 1 && (
              <div style={{ display: 'flex', gap: '0.4rem', alignItems: 'center' }}>
                <button type="button" className="btn btn-secondary btn-sm" disabled={loading || page <= 1} onClick={() => { setPage(page - 1); setChecked({}); }}>← Sebelumnya</button>
                <span>Hal. {page} / {pageCount}</span>
                <button type="button" className="btn btn-secondary btn-sm" disabled={loading || page >= pageCount} onClick={() => { setPage(page + 1); setChecked({}); }}>Berikutnya →</button>
              </div>
            )}
          </div>
        </div>

        {sel && (
          <AttendanceEditPanel
            key={`${sel.employee.id}|${sel.date}`}
            employee={sel.employee}
            date={sel.date}
            onDateChange={(d) => setSel(s => ({ ...s, date: d }))}
            onClose={() => setSel(null)}
            onChanged={load} />
        )}
      </div>
    </>
  );
}

// A punch time, with its source tagged unless it came from the face kiosk.
function Time({ ts, src }) {
  const t = fmtTime(ts);
  if (!t) return <span style={{ color: 'var(--ink-3)' }}>—</span>;
  return (
    <>
      <div style={{ fontWeight: 700 }}>{t}</div>
      {SOURCE_LABEL[src] && <span style={{ display: 'inline-block', marginTop: 3, fontSize: '0.68rem', fontWeight: 600, padding: '0.05rem 0.35rem', borderRadius: 4, background: '#f1f3f5', color: '#4a505e' }}>{SOURCE_LABEL[src]}</span>}
    </>
  );
}

const filterLabel = { display: 'flex', flexDirection: 'column', gap: '0.2rem', fontSize: '0.72rem', fontWeight: 600, color: 'var(--ink-3)' };
const th = { padding: '0.6rem 0.7rem', fontSize: '0.7rem', color: 'var(--ink-3)', textTransform: 'uppercase', letterSpacing: '0.04em', fontWeight: 700 };
const td = { padding: '0.6rem 0.7rem', verticalAlign: 'top' };
const sub = { fontSize: '0.74rem', color: 'var(--ink-3)' };
const banner = { padding: '0.55rem 0.85rem', borderRadius: 8, fontSize: '0.85rem', marginBottom: '0.8rem', display: 'flex', justifyContent: 'space-between', gap: '0.75rem' };
const closeX = { border: 'none', background: 'none', color: 'inherit', fontWeight: 700, cursor: 'pointer', fontSize: '1rem' };

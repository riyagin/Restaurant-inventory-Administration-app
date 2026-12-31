import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { getAttendanceRoster, getBranches } from '../../api';
import { fmtTime, todayWIB } from '../../time';
import { isBranchOperator } from '../../roles';
import PersonAvatar from '../../components/PersonAvatar';
import SearchBox from '../../components/SearchBox';
import { HistoryButton } from './AttendanceStatusDialog';

// "Per Shift / Divisi": the day's roster grouped by shift or by division, so HR
// can see at a glance who has not arrived yet. Rows come from
// GET /api/hr/attendance/roster, which starts from the roster rather than from
// attendance records — someone who has not punched is a row, not a gap.

const ARRIVAL = {
  not_arrived: { label: 'Belum datang', color: '#b91c1c', bg: '#fee2e2', order: 0 },
  upcoming:    { label: 'Shift belum mulai', color: '#475569', bg: '#f1f5f9', order: 1 },
  arrived:     { label: 'Sudah datang', color: '#166534', bg: '#dcfce7', order: 2 },
  leave:       { label: 'Libur', color: '#1565c0', bg: '#e3f2fd', order: 3 },
  closed:      { label: 'Cabang tutup', color: '#8e2a1f', bg: '#fdf1f0', order: 4 },
  no_shift:    { label: 'Tanpa shift', color: '#6b7280', bg: '#f3f4f6', order: 5 },
};
const SUMMARY_ORDER = ['not_arrived', 'upcoming', 'arrived', 'leave', 'closed', 'no_shift'];
const REFRESH_MS = 60_000;

const fmtOverdue = (m) => (m >= 60 ? `${Math.floor(m / 60)} j ${m % 60} mnt` : `${m} mnt`);

// One group per shift (sorted by start time) or per division (by name); the
// "none" group goes last. Shifts and divisions belong to a branch, so with
// every branch in view the branch name is part of the label.
function buildGroups(rows, by, multiBranch) {
  const groups = new Map();
  for (const r of rows) {
    const item = by === 'shift' ? r.shift : r.division;
    const key = item ? item.id : 'none';
    if (!groups.has(key)) {
      groups.set(key, {
        key,
        none: !item,
        title: item ? (by === 'shift' ? `${item.name} (${item.code})` : item.name)
          : (by === 'shift' ? 'Tidak dijadwalkan' : 'Tanpa divisi'),
        subtitle: [
          item && by === 'shift' ? `${item.start}–${item.end}` : '',
          item && multiBranch ? r.branch_name : '',
        ].filter(Boolean).join(' · '),
        color: by === 'shift' && item ? item.color : null,
        sortKey: item ? (by === 'shift' ? `${item.start} ${item.name}` : item.name) : '￿',
        rows: [],
      });
    }
    groups.get(key).rows.push(r);
  }
  const list = [...groups.values()].sort((a, b) => a.sortKey.localeCompare(b.sortKey, 'id'));
  for (const g of list) {
    g.rows.sort((a, b) => (ARRIVAL[a.arrival].order - ARRIVAL[b.arrival].order)
      || (b.minutes_overdue - a.minutes_overdue)
      || a.full_name.localeCompare(b.full_name, 'id'));
    g.count = {};
    for (const r of g.rows) g.count[r.arrival] = (g.count[r.arrival] || 0) + 1;
    // "Expected" = rostered and not on leave / branch closed.
    g.expected = (g.count.not_arrived || 0) + (g.count.upcoming || 0) + (g.count.arrived || 0);
  }
  return list;
}

function ArrivalPill({ arrival }) {
  // Arrived and shift-not-started are the normal states — the detail line already says which.
  if (arrival === 'arrived' || arrival === 'upcoming') return null;
  const a = ARRIVAL[arrival];
  return <span style={{ background: a.bg, color: a.color, padding: '0.1rem 0.5rem', borderRadius: 999, fontSize: '0.72rem', fontWeight: 700, whiteSpace: 'nowrap' }}>{a.label}</span>;
}

function RosterRow({ r, by, onHistory }) {
  const other = by === 'shift' ? r.division?.name : (r.shift ? `${r.shift.code} ${r.shift.start}–${r.shift.end}` : null);
  let detail;
  switch (r.arrival) {
    case 'not_arrived': detail = <span style={{ color: '#b91c1c', fontWeight: 600 }}>lewat {fmtOverdue(r.minutes_overdue)} dari mulai shift</span>; break;
    case 'upcoming':    detail = `mulai ${r.shift.start}`; break;
    case 'arrived':
      detail = <>
        Masuk <strong>{fmtTime(r.check_in) || '—'}</strong>
        {r.check_out && <> · Pulang <strong>{fmtTime(r.check_out)}</strong></>}
        {r.is_late && r.late_minutes > 0 && <span style={{ color: '#b45309', fontWeight: 600 }}> · terlambat {r.late_minutes} mnt</span>}
      </>;
      break;
    case 'leave':       detail = r.leave_type_name || 'Libur'; break;
    default:            detail = null;
  }
  const attention = r.arrival === 'not_arrived';
  return (
    <div style={{
      display: 'flex', alignItems: 'center', gap: '0.6rem', padding: '0.5rem 0.75rem',
      borderTop: '1px solid #f0f1f4', background: attention ? '#fff7f7' : undefined,
      opacity: r.arrival === 'leave' || r.arrival === 'closed' || r.arrival === 'no_shift' ? 0.7 : 1,
    }}>
      <Link to={`/hr/employees/${r.employee_id}`} style={{ flexShrink: 0 }}>
        <PersonAvatar name={r.full_name} facePhotoPath={r.face_photo_path} size={30} />
      </Link>
      <div style={{ minWidth: 0, flex: 1 }}>
        <div style={{ fontWeight: 600, fontSize: '0.88rem', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
          <Link to={`/hr/employees/${r.employee_id}`} style={{ color: 'inherit', textDecoration: 'none' }}>{r.full_name}</Link>
          <span style={{ fontWeight: 400, color: '#999', fontFamily: 'monospace', fontSize: '0.72rem', marginLeft: '0.4rem' }}>{r.employee_code}</span>
        </div>
        <div style={{ fontSize: '0.78rem', color: '#667' }}>
          {other && <span style={{ marginRight: '0.4rem' }}>{other} ·</span>}
          {detail}
        </div>
      </div>
      <ArrivalPill arrival={r.arrival} />
      {onHistory && <HistoryButton onClick={() => onHistory(r)} emphasis={r.arrival === 'not_arrived'} />}
    </div>
  );
}

function GroupCard({ g, by, onHistory }) {
  const missing = g.count.not_arrived || 0;
  const arrived = g.count.arrived || 0;
  return (
    <div className="card" style={{ padding: 0, overflow: 'hidden', borderTop: `4px solid ${g.color || (missing ? '#ef4444' : '#d4d9e2')}` }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', padding: '0.65rem 0.75rem', flexWrap: 'wrap' }}>
        <div style={{ minWidth: 0, flex: 1 }}>
          <div style={{ fontWeight: 700, fontSize: '0.95rem' }}>{g.title}</div>
          {g.subtitle && <div style={{ fontSize: '0.75rem', color: '#778' }}>{g.subtitle}</div>}
        </div>
        {g.expected > 0 && (
          <span style={{ fontSize: '0.8rem', color: '#445', fontVariantNumeric: 'tabular-nums' }}>
            <strong>{arrived}</strong>/{g.expected} datang
          </span>
        )}
        {missing > 0 && (
          <span style={{ background: '#b91c1c', color: '#fff', borderRadius: 999, padding: '0.1rem 0.55rem', fontSize: '0.75rem', fontWeight: 700 }}>
            {missing} belum datang
          </span>
        )}
      </div>
      {g.rows.map(r => <RosterRow key={r.employee_id} r={r} by={by} onHistory={onHistory} />)}
    </div>
  );
}

export default function AttendanceRoster({ onHistory }) {
  const operator = isBranchOperator();
  const [date, setDate] = useState(todayWIB());
  const [branchId, setBranchId] = useState('');
  const [branches, setBranches] = useState([]);
  const [by, setBy] = useState('shift'); // 'shift' | 'division'
  const [onlyMissing, setOnlyMissing] = useState(false);
  const [search, setSearch] = useState('');
  const [rows, setRows] = useState([]);
  const [serverTime, setServerTime] = useState(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  useEffect(() => { if (!operator) getBranches().then(r => setBranches(r.data || [])).catch(() => {}); }, [operator]);

  const load = useCallback(async ({ quiet = false } = {}) => {
    if (!quiet) setLoading(true);
    try {
      const params = { date };
      if (branchId) params.branch_id = branchId;
      const { data } = await getAttendanceRoster(params);
      setRows(data.employees || []);
      setServerTime(data.server_time);
      setError('');
    } catch {
      setError('Gagal memuat daftar hadir');
    } finally {
      setLoading(false);
    }
  }, [date, branchId]);

  useEffect(() => {
    load();
    // Today's view refreshes itself so a check-in made a minute ago shows up.
    if (date !== todayWIB()) return undefined;
    const t = setInterval(() => load({ quiet: true }), REFRESH_MS);
    return () => clearInterval(t);
  }, [load, date]);

  const needle = search.trim().toLowerCase();
  const filtered = rows.filter(r =>
    (!onlyMissing || r.arrival === 'not_arrived')
    && (!needle || `${r.full_name} ${r.employee_code}`.toLowerCase().includes(needle)));
  const multiBranch = new Set(rows.map(r => r.branch_id)).size > 1;
  const groups = buildGroups(filtered, by, multiBranch);
  const counts = {};
  for (const r of rows) counts[r.arrival] = (counts[r.arrival] || 0) + 1;
  const isToday = date === todayWIB();

  return (
    <>
      <div className="card" style={{ marginBottom: '1rem', display: 'flex', flexWrap: 'wrap', gap: '0.6rem', alignItems: 'center' }}>
        <input type="date" value={date} max={todayWIB()} onChange={e => setDate(e.target.value)} style={{ fontWeight: 600 }} />
        {!isToday && <button className="btn btn-secondary btn-sm" onClick={() => setDate(todayWIB())}>Hari Ini</button>}
        {!operator && (
          <select value={branchId} onChange={e => setBranchId(e.target.value)} style={{ fontSize: '0.85rem' }}>
            <option value="">Semua Cabang</option>
            {branches.map(b => <option key={b.id} value={b.id}>{b.name}</option>)}
          </select>
        )}
        <div role="group" aria-label="Kelompokkan" style={{ display: 'inline-flex', border: '1px solid #d4d9e2', borderRadius: 8, overflow: 'hidden' }}>
          {[['shift', 'Per Shift'], ['division', 'Per Divisi']].map(([k, label]) => (
            <button key={k} onClick={() => setBy(k)} aria-pressed={by === k}
              style={{ border: 'none', padding: '0.35rem 0.8rem', fontSize: '0.82rem', cursor: 'pointer',
                background: by === k ? 'var(--accent, #2563eb)' : '#fff', color: by === k ? '#fff' : '#445', fontWeight: by === k ? 700 : 500 }}>
              {label}
            </button>
          ))}
        </div>
        <SearchBox value={search} onChange={setSearch} placeholder="Cari nama / kode…" />
        <label style={{ display: 'flex', alignItems: 'center', gap: '0.3rem', fontSize: '0.82rem', whiteSpace: 'nowrap' }}>
          <input type="checkbox" checked={onlyMissing} onChange={e => setOnlyMissing(e.target.checked)} />
          Hanya yang belum datang
        </label>
        <span style={{ marginLeft: 'auto', fontSize: '0.75rem', color: '#889' }}>
          {isToday && serverTime && <>Jam server {fmtTime(serverTime)} · diperbarui tiap menit</>}
        </span>
      </div>

      {error && <div style={{ background: '#fce8e6', color: '#c5221f', padding: '0.5rem 0.75rem', borderRadius: 6, fontSize: '0.85rem', marginBottom: '1rem' }}>{error}</div>}

      {!loading && rows.length > 0 && (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.4rem', marginBottom: '1rem' }}>
          {SUMMARY_ORDER.filter(k => counts[k]).map(k => (
            <span key={k} style={{ background: ARRIVAL[k].bg, color: ARRIVAL[k].color, padding: '0.25rem 0.7rem', borderRadius: 999, fontSize: '0.8rem', fontWeight: 600 }}>
              {ARRIVAL[k].label} <strong style={{ marginLeft: '0.2rem' }}>{counts[k]}</strong>
            </span>
          ))}
        </div>
      )}

      {loading ? (
        <div className="card" style={{ textAlign: 'center', padding: '2.5rem', color: '#aaa' }}>Memuat…</div>
      ) : groups.length === 0 ? (
        <div className="card" style={{ textAlign: 'center', padding: '2.5rem', color: '#888' }}>
          {onlyMissing && rows.length > 0 ? 'Semua karyawan yang dijadwalkan sudah datang.' : 'Tidak ada karyawan untuk filter ini.'}
        </div>
      ) : (
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(min(100%, 340px), 1fr))', gap: '0.75rem', alignItems: 'start' }}>
          {groups.map(g => <GroupCard key={g.key} g={g} by={by} onHistory={onHistory} />)}
        </div>
      )}
    </>
  );
}

import { useEffect, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import { getEmployees, getBranches, getDivisions, getPositions, getContractAlerts } from '../../api';
import PersonAvatar from '../../components/PersonAvatar';
import { canUseHR } from '../../roles';


const canEdit = canUseHR;

// Whole-day difference between a contract end date and today (negative = overdue).
const DAY_MS = 86400000;
function contractDaysLeft(dateStr) {
  if (!dateStr) return null;
  const end = new Date(dateStr); end.setHours(0, 0, 0, 0);
  const today = new Date(); today.setHours(0, 0, 0, 0);
  return Math.round((end - today) / DAY_MS);
}

// Label for the "days remaining" state of a contract that is in its final month.
function expiryLabel(days) {
  if (days == null) return '';
  if (days < 0) return `Berakhir ${Math.abs(days)} hari lalu`;
  if (days === 0) return 'Berakhir hari ini';
  return `Berakhir dalam ${days} hari`;
}

const STATUS_STYLES = {
  active:   { label: 'Aktif',    bg: '#e6f4ea', color: '#1e7e34' },
  inactive: { label: 'Nonaktif', bg: '#fce8e6', color: '#c5221f' },
  resigned: { label: 'Resign',   bg: '#f3e8ff', color: '#7b2cbf' },
};

// Row tint per employment type, so the list reads at a glance: tetap stays
// plain, kontrak is blue, masa percobaan amber (paid daily). The left edge
// carries the colour too, which survives the hover background.
const TYPE_ROWS = {
  permanent: { label: 'Tetap',          bg: undefined, edge: '#c3c8d2', chip: '#ffffff' },
  contract:  { label: 'Kontrak',        bg: '#f2f7ff', edge: '#1967d2', chip: '#e8f0fe' },
  probation: { label: 'Masa Percobaan', bg: '#fff8eb', edge: '#e0a100', chip: '#fff4e0' },
};

function rowStyle(type) {
  const t = TYPE_ROWS[type] || TYPE_ROWS.permanent;
  return { cursor: 'pointer', background: t.bg, boxShadow: `inset 4px 0 0 ${t.edge}` };
}

// Legend that doubles as a quick filter on employment type.
function TypeLegend({ value, onChange }) {
  const chip = (key, label, t) => {
    const active = value === key;
    return (
      <button
        key={key || 'all'}
        type="button"
        onClick={() => onChange(active ? '' : key)}
        title={active ? 'Klik lagi untuk menampilkan semua tipe' : `Tampilkan hanya ${label}`}
        style={{
          display: 'inline-flex', alignItems: 'center', gap: 6, padding: '0.25rem 0.65rem',
          borderRadius: 999, fontSize: '0.8rem', cursor: 'pointer',
          border: `1px solid ${active ? (t?.edge || '#1967d2') : '#dfe3ea'}`,
          background: active ? (t?.chip || '#e8f0fe') : '#fff',
          fontWeight: active ? 600 : 400,
        }}
      >
        {t && <span style={{ width: 10, height: 10, borderRadius: 2, background: t.edge }} />}
        {label}
      </button>
    );
  };
  return (
    <div style={{ display: 'flex', gap: '0.4rem', flexWrap: 'wrap', alignItems: 'center', marginBottom: '0.75rem' }}>
      <span style={{ fontSize: '0.8rem', color: '#8a93a6', marginRight: 4 }}>Tipe:</span>
      {chip('', 'Semua', null)}
      {Object.entries(TYPE_ROWS).map(([k, t]) => chip(k, t.label, t))}
      {value === 'probation' && (
        <Link to="/hr/probation" style={{ fontSize: '0.8rem', marginLeft: 8 }}>Buka pelacakan masa percobaan →</Link>
      )}
    </div>
  );
}

// Indicators below tag only the exception; the normal state (active, face
// enrolled, permanent) stays blank so the odd rows stand out.
function StatusBadge({ status }) {
  if (status === 'active') return null;
  const s = STATUS_STYLES[status] || STATUS_STYLES.inactive;
  return <span className="badge" style={{ background: s.bg, color: s.color }}>{s.label}</span>;
}

function FaceBadge({ hasFace }) {
  if (hasFace) return null;
  return <span className="badge" style={{ background: '#eef1f6', color: '#8a93a6' }} title="Belum ada data wajah">Belum</span>;
}

function EmploymentBadge({ type, contractEnd }) {
  if (type === 'probation') {
    const days = contractDaysLeft(contractEnd);
    const ending = days != null && days <= 7;
    return (
      <span style={{ display: 'inline-flex', flexDirection: 'column', gap: 2 }}>
        <span className="badge" style={{ background: ending ? '#fdece9' : '#fff4e0', color: ending ? '#c5221f' : '#b26a00' }}>
          Percobaan · Harian{ending ? ' ⚠' : ''}
        </span>
        {contractEnd && (
          <span style={{ fontSize: '0.72rem', color: ending ? '#c5221f' : '#8a93a6' }}>
            s.d. {new Date(contractEnd).toLocaleDateString('id-ID')}
          </span>
        )}
      </span>
    );
  }
  if (type !== 'contract') return null; // tetap (permanent)
  const days = contractDaysLeft(contractEnd);
  const expiring = days != null && days <= 30;
  return (
    <span style={{ display: 'inline-flex', flexDirection: 'column', gap: 2 }}>
      <span className="badge" style={{ background: expiring ? '#fdece9' : '#e8f0fe', color: expiring ? '#c5221f' : '#1967d2' }}>
        Kontrak{expiring ? ' ⚠' : ''}
      </span>
      {contractEnd && (
        <span style={{ fontSize: '0.72rem', color: expiring ? '#c5221f' : '#8a93a6' }}>
          {new Date(contractEnd).toLocaleDateString('id-ID')}
        </span>
      )}
    </span>
  );
}

function SortHeader({ col, sort, dir, onSort, children }) {
  return (
    <th
      onClick={() => onSort(col)}
      style={{ cursor: 'pointer', userSelect: 'none', whiteSpace: 'nowrap' }}
      title="Klik untuk mengurutkan"
    >
      {children}
      <span style={{ color: sort === col ? '#1967d2' : '#c3c8d2', marginLeft: 4 }}>
        {sort === col ? (dir === 'asc' ? '▲' : '▼') : '↕'}
      </span>
    </th>
  );
}

export default function Employees() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const [rows, setRows]         = useState([]);
  const [total, setTotal]       = useState(0);
  const [branches, setBranches] = useState([]);
  const [divisions, setDivisions] = useState([]);
  const [positions, setPositions] = useState([]);
  const [loading, setLoading]   = useState(true);

  const [q, setQ]                 = useState('');
  const [branchId, setBranchId]   = useState('');
  const [divisionId, setDivisionId] = useState(''); // '' | 'none' | division id
  const [positionId, setPositionId] = useState('');
  const [status, setStatus]       = useState('');
  const [employmentType, setEmploymentType] = useState(() => searchParams.get('employment_type') || '');
  const [face, setFace]           = useState(''); // '' | enrolled | not
  const [page, setPage]           = useState(1);
  const [sort, setSort]           = useState('name'); // name | join_date | code
  const [dir, setDir]             = useState('asc');   // asc | desc
  const limit = 25;

  const [alerts, setAlerts] = useState([]);

  const editable = canEdit();

  const fmtDate = (d) => d ? new Date(d).toLocaleDateString('id-ID') : '-';

  const load = () => {
    setLoading(true);
    getEmployees({ q, branch_id: branchId, division_id: divisionId, position_id: positionId, status, employment_type: employmentType, face, sort, dir, page, limit })
      .then(r => {
        setRows(r.data?.data || []);
        setTotal(r.data?.total || 0);
      })
      .catch(() => { setRows([]); setTotal(0); })
      .finally(() => setLoading(false));
  };

  useEffect(() => {
    getBranches().then(r => setBranches(r.data)).catch(() => {});
    getDivisions().then(r => setDivisions(r.data || [])).catch(() => {});
    getPositions().then(r => setPositions(r.data)).catch(() => {});
    getContractAlerts().then(r => setAlerts(r.data?.data || [])).catch(() => setAlerts([]));
  }, []);

  useEffect(() => { load(); }, [q, branchId, divisionId, positionId, status, employmentType, face, sort, dir, page]); // eslint-disable-line react-hooks/exhaustive-deps -- reload on filter change only

  const totalPages = Math.max(1, Math.ceil(total / limit));

  // Toggle sort: click a column to sort by it; click again to flip direction.
  const toggleSort = (col) => {
    setPage(1);
    if (sort === col) {
      setDir(d => (d === 'asc' ? 'desc' : 'asc'));
    } else {
      setSort(col);
      setDir('asc');
    }
  };


  return (
    <>
      <div className="page-header">
        <h1>Karyawan</h1>
        {editable && (
          <Link to="/hr/employees/new" className="btn btn-primary">+ Tambah Karyawan</Link>
        )}
      </div>

      {alerts.length > 0 && (
        <div
          className="card"
          style={{ marginBottom: '1rem', borderLeft: '4px solid #f0a020', background: '#fffaf0' }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', marginBottom: '0.5rem' }}>
            <span style={{ fontSize: '1.1rem' }}>⚠️</span>
            <strong style={{ color: '#a06800' }}>
              {alerts.length} kontrak karyawan memasuki bulan terakhir
            </strong>
          </div>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.5rem' }}>
            {alerts.map(a => (
              <Link
                key={a.id}
                to={`/hr/employees/${a.id}`}
                style={{
                  display: 'inline-flex', alignItems: 'center', gap: '0.4rem',
                  padding: '0.3rem 0.6rem', borderRadius: '6px', background: '#fff',
                  border: '1px solid #f0d090', fontSize: '0.85rem', textDecoration: 'none', color: '#333',
                }}
              >
                <strong>{a.full_name}</strong>
                <span style={{ color: a.days_remaining < 0 ? '#c5221f' : '#a06800' }}>
                  · {expiryLabel(a.days_remaining)}
                </span>
              </Link>
            ))}
          </div>
        </div>
      )}

      <div className="card" style={{ marginBottom: '1rem' }}>
        <div style={{ display: 'flex', gap: '0.75rem', flexWrap: 'wrap', alignItems: 'flex-end' }}>
          <div className="form-group" style={{ margin: 0, flex: '1 1 220px' }}>
            <label>Cari</label>
            <input
              value={q}
              onChange={e => { setPage(1); setQ(e.target.value); }}
              placeholder="Nama atau kode karyawan"
            />
          </div>
          <div className="form-group" style={{ margin: 0, flex: '1 1 160px' }}>
            <label>Cabang</label>
            <select value={branchId} onChange={e => { setPage(1); setBranchId(e.target.value); setDivisionId(''); }}>
              <option value="">Semua Cabang</option>
              {branches.map(b => <option key={b.id} value={b.id}>{b.name}</option>)}
            </select>
          </div>
          <div className="form-group" style={{ margin: 0, flex: '1 1 160px' }}>
            <label>Divisi</label>
            <select value={divisionId} onChange={e => { setPage(1); setDivisionId(e.target.value); }}>
              <option value="">Semua Divisi</option>
              <option value="none">Tanpa divisi</option>
              {/* Each branch owns its own divisions (several "Dapur"s), so name the branch unless one is picked. */}
              {divisions.filter(d => !branchId || d.branch_id === branchId).map(d => (
                <option key={d.id} value={d.id}>{branchId ? d.name : `${d.name} — ${d.branch_name}`}</option>
              ))}
            </select>
          </div>
          <div className="form-group" style={{ margin: 0, flex: '1 1 160px' }}>
            <label>Jabatan</label>
            <select value={positionId} onChange={e => { setPage(1); setPositionId(e.target.value); }}>
              <option value="">Semua Jabatan</option>
              {positions.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </div>
          <div className="form-group" style={{ margin: 0, flex: '1 1 140px' }}>
            <label>Status</label>
            <select value={status} onChange={e => { setPage(1); setStatus(e.target.value); }}>
              <option value="">Semua Status</option>
              <option value="active">Aktif</option>
              <option value="inactive">Nonaktif</option>
              <option value="resigned">Resign</option>
            </select>
          </div>
          <div className="form-group" style={{ margin: 0, flex: '1 1 140px' }}>
            <label>Tipe</label>
            <select value={employmentType} onChange={e => { setPage(1); setEmploymentType(e.target.value); }}>
              <option value="">Semua Tipe</option>
              <option value="permanent">Tetap</option>
              <option value="contract">Kontrak</option>
              <option value="probation">Masa Percobaan</option>
            </select>
          </div>
          <div className="form-group" style={{ margin: 0, flex: '1 1 160px' }}>
            <label>Data Wajah</label>
            <select value={face} onChange={e => { setPage(1); setFace(e.target.value); }}>
              <option value="">Semua</option>
              <option value="enrolled">Sudah terdaftar</option>
              <option value="not">Belum terdaftar</option>
            </select>
          </div>
        </div>
      </div>

      <div className="card">
        <TypeLegend value={employmentType} onChange={(v) => { setPage(1); setEmploymentType(v); }} />
        <table>
          <thead>
            <tr>
              <th>Foto</th>
              <SortHeader sort={sort} dir={dir} onSort={toggleSort} col="code">Kode</SortHeader>
              <SortHeader sort={sort} dir={dir} onSort={toggleSort} col="name">Nama</SortHeader>
              <th>Jabatan</th>
              <th>Cabang</th>
              <th>Divisi</th>
              <th>Tipe</th>
              <SortHeader sort={sort} dir={dir} onSort={toggleSort} col="join_date">Tgl Bergabung</SortHeader>
              <th>Status</th>
              <th>Wajah</th>
            </tr>
          </thead>
          <tbody>
            {loading ? (
              <tr><td colSpan={10} style={{ textAlign: 'center', color: '#999', padding: '2rem' }}>Memuat...</td></tr>
            ) : rows.length === 0 ? (
              <tr><td colSpan={10} style={{ textAlign: 'center', color: '#999', padding: '2rem' }}>Belum ada karyawan</td></tr>
            ) : rows.map(e => (
              <tr key={e.id} style={rowStyle(e.employment_type)} onClick={() => navigate(`/hr/employees/${e.id}`)}>
                <td>
                  <PersonAvatar name={e.full_name} facePhotoPath={e.face_photo_path} photoPath={e.photo_path} size={36} />
                </td>
                <td style={{ fontFamily: 'monospace' }}>{e.employee_code}</td>
                <td style={{ fontWeight: 500 }}>{e.full_name}</td>
                <td>{e.position_name}</td>
                <td>{e.branch_name}</td>
                <td style={e.division_name ? undefined : { color: '#999' }}>{e.division_name || '-'}</td>
                <td><EmploymentBadge type={e.employment_type} contractEnd={e.contract_end_date} /></td>
                <td style={{ color: '#888', fontSize: '0.85rem' }}>{fmtDate(e.join_date)}</td>
                <td><StatusBadge status={e.status} /></td>
                <td><FaceBadge hasFace={e.has_face} /></td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: '1rem' }}>
        <span style={{ color: '#888', fontSize: '0.85rem' }}>Total {total} karyawan</span>
        <div style={{ display: 'flex', gap: '0.5rem', alignItems: 'center' }}>
          <button className="btn btn-secondary btn-sm" disabled={page <= 1} onClick={() => setPage(p => Math.max(1, p - 1))}>Sebelumnya</button>
          <span style={{ fontSize: '0.85rem' }}>Halaman {page} / {totalPages}</span>
          <button className="btn btn-secondary btn-sm" disabled={page >= totalPages} onClick={() => setPage(p => p + 1)}>Berikutnya</button>
        </div>
      </div>
    </>
  );
}

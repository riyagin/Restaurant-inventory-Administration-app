import { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import {
  getProbationTracking, getProbationPayments, createProbationPayment, cancelProbationPayment, getBranches,
} from '../../api';
import PersonAvatar from '../../components/PersonAvatar';
import CurrencyInput from '../../components/CurrencyInput';
import RowActions from '../../components/RowActions';
import { canApprove } from '../../roles';

// Masa Percobaan: who is still on probation, how long they have left, their
// attendance during it, and the daily cash pay (outside payroll; payroll pays
// base salary only for the days after probation — service/probation.go).

const rupiah = (n) => new Intl.NumberFormat('id-ID', { style: 'currency', currency: 'IDR', maximumFractionDigits: 0 }).format(n || 0);
const fmtDate = (d) => (d ? new Date(d).toLocaleDateString('id-ID', { day: 'numeric', month: 'short', year: 'numeric' }) : '-');
const isoDay = (d) => (d ? String(d).slice(0, 10) : '');
const errMsg = (e, fallback) => e?.response?.data?.error || fallback;

const ATT_LABEL = { present: 'Hadir', absent: 'Alpa', leave: 'Libur', holiday: 'Libur Nasional', closed: 'Cabang Tutup' };
const TYPE_LABEL = { permanent: 'Tetap', contract: 'Kontrak', probation: 'Masa Percobaan' };

function remainingLabel(days) {
  if (days < 0) return `Lewat ${Math.abs(days)} hari`;
  if (days === 0) return 'Berakhir hari ini';
  return `${days} hari lagi`;
}

function remainingTone(days) {
  if (days < 0) return { color: '#c5221f', bar: '#d93025' };
  if (days <= 7) return { color: '#b26a00', bar: '#f0a020' };
  return { color: '#1e7e34', bar: '#34a853' };
}

function Tile({ label, value, hint, tone }) {
  return (
    <div className="card" style={{ flex: '1 1 180px', margin: 0, padding: '0.9rem 1rem', borderLeft: `4px solid ${tone}` }}>
      <div style={{ fontSize: '0.78rem', color: 'var(--ink-3, #6b7280)' }}>{label}</div>
      <div style={{ fontSize: '1.35rem', fontWeight: 600, marginTop: 2 }}>{value}</div>
      {hint && <div style={{ fontSize: '0.75rem', color: 'var(--ink-3, #8a93a6)', marginTop: 2 }}>{hint}</div>}
    </div>
  );
}

function Progress({ pct, days }) {
  const tone = remainingTone(days);
  return (
    <div style={{ minWidth: 130 }}>
      <div style={{ height: 6, borderRadius: 3, background: '#eceff4', overflow: 'hidden' }}>
        <div style={{ width: `${Math.max(2, Math.min(100, pct))}%`, height: '100%', background: tone.bar }} />
      </div>
      <div style={{ fontSize: '0.8rem', color: tone.color, marginTop: 3, fontWeight: 500 }}>{remainingLabel(days)}</div>
    </div>
  );
}

function PayModal({ emp, today, onClose, onSaved }) {
  const [payDate, setPayDate] = useState(today);
  const [amount, setAmount] = useState(emp.daily_rate || '');
  const [note, setNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');

  const submit = async () => {
    setSaving(true); setError('');
    try {
      await createProbationPayment({ employee_id: emp.id, pay_date: payDate, amount: Number(amount) || 0, note });
      onSaved();
    } catch (e) {
      setError(errMsg(e, 'Gagal menyimpan pembayaran'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="prob-pay-title" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="card modal-card">
        <h2 id="prob-pay-title">Bayar upah harian</h2>
        <p style={{ fontSize: '0.85rem', color: 'var(--ink-3)', marginBottom: '0.75rem' }}>
          <strong>{emp.full_name}</strong> ({emp.employee_code}). Dibayar tunai dan dicatat ke jurnal
          (Beban Gaji – {emp.branch_name} / Kas). Satu tanggal hanya bisa dibayar sekali.
        </p>
        <div className="form-group">
          <label>Tanggal</label>
          <input type="date" value={payDate} min={isoDay(emp.join_date)} max={today} onChange={(e) => setPayDate(e.target.value)} />
        </div>
        <div className="form-group">
          <label>Nominal</label>
          <CurrencyInput value={amount} onChange={(e) => setAmount(e.target.value)} />
          <small style={{ color: 'var(--ink-3)' }}>
            {emp.daily_rate ? `Upah harian di struktur gaji: ${rupiah(emp.daily_rate)}` : 'Belum ada upah harian di struktur gaji — isi nominal.'}
          </small>
        </div>
        <div className="form-group">
          <label>Catatan (opsional)</label>
          <input value={note} onChange={(e) => setNote(e.target.value)} placeholder="mis. dibayar setengah hari" />
        </div>
        {error && <div style={{ color: '#c5221f', fontSize: '0.85rem', marginBottom: '0.75rem' }}>{error}</div>}
        <div style={{ display: 'flex', gap: '0.5rem', justifyContent: 'flex-end' }}>
          <button type="button" className="btn btn-secondary" onClick={onClose}>Batal</button>
          <button type="button" className="btn btn-primary" disabled={saving || !payDate || !(Number(amount) > 0)} onClick={submit}>
            {saving ? 'Menyimpan…' : 'Bayar'}
          </button>
        </div>
      </div>
    </div>
  );
}

function CancelModal({ payment, onClose, onSaved }) {
  const [reason, setReason] = useState('');
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const submit = async () => {
    setSaving(true); setError('');
    try {
      await cancelProbationPayment(payment.id, reason.trim());
      onSaved();
    } catch (e) {
      setError(errMsg(e, 'Gagal membatalkan pembayaran'));
    } finally {
      setSaving(false);
    }
  };
  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="prob-cancel-title" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="card modal-card">
        <h2 id="prob-cancel-title">Batalkan pembayaran</h2>
        <p style={{ fontSize: '0.85rem', color: 'var(--ink-3)', marginBottom: '0.75rem' }}>
          {payment.employee_name}, {fmtDate(payment.pay_date)} — {rupiah(payment.amount)}. Jurnalnya dibalik dengan tanggal hari ini; data pembayaran tetap tersimpan sebagai dibatalkan.
        </p>
        <div className="form-group">
          <label>Alasan (wajib)</label>
          <input value={reason} onChange={(e) => setReason(e.target.value)} autoFocus />
        </div>
        {error && <div style={{ color: '#c5221f', fontSize: '0.85rem', marginBottom: '0.75rem' }}>{error}</div>}
        <div style={{ display: 'flex', gap: '0.5rem', justifyContent: 'flex-end' }}>
          <button type="button" className="btn btn-secondary" onClick={onClose}>Tutup</button>
          <button type="button" className="btn btn-danger" disabled={saving || !reason.trim()} onClick={submit}>
            {saving ? 'Membatalkan…' : 'Batalkan Pembayaran'}
          </button>
        </div>
      </div>
    </div>
  );
}

export default function ProbationTracking() {
  const navigate = useNavigate();
  const [branches, setBranches] = useState([]);
  const [branchId, setBranchId] = useState('');
  const [data, setData] = useState({ today: '', employees: [], ended_recently: [] });
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const [payments, setPayments] = useState([]);
  const [payEmp, setPayEmp] = useState(null);        // employee row being paid
  const [cancelling, setCancelling] = useState(null); // payment being cancelled
  const [histEmp, setHistEmp] = useState('');         // '' = everyone
  const [showCancelled, setShowCancelled] = useState(false);
  const [flash, setFlash] = useState('');

  const approver = canApprove();

  // State is only set once the request settles (no synchronous setState in
  // the effect); the previous rows stay on screen while a reload is in flight.
  const load = () => {
    getProbationTracking({ branch_id: branchId || undefined })
      .then((r) => { setData(r.data || { employees: [], ended_recently: [] }); setError(''); })
      .catch((e) => setError(errMsg(e, 'Gagal memuat data masa percobaan')))
      .finally(() => setLoading(false));
  };
  const loadPayments = () => {
    const from = new Date(); from.setDate(from.getDate() - 60);
    getProbationPayments({
      branch_id: branchId || undefined,
      employee_id: histEmp || undefined,
      from: from.toISOString().slice(0, 10),
      include_cancelled: showCancelled ? 'true' : undefined,
    })
      .then((r) => setPayments(r.data || []))
      .catch(() => setPayments([]));
  };

  useEffect(() => { getBranches().then((r) => setBranches(r.data || [])).catch(() => {}); }, []);
  useEffect(() => { load(); }, [branchId]); // eslint-disable-line react-hooks/exhaustive-deps -- reload on filter change only
  useEffect(() => { loadPayments(); }, [branchId, histEmp, showCancelled]); // eslint-disable-line react-hooks/exhaustive-deps -- reload on filter change only

  const rows = useMemo(() => data.employees || [], [data]);
  const today = data.today || new Date().toISOString().slice(0, 10);

  const stats = useMemo(() => {
    let endingSoon = 0, overdue = 0, owed = 0, paidTotal = 0;
    for (const e of rows) {
      if (e.days_remaining < 0) overdue++;
      else if (e.days_remaining <= 7) endingSoon++;
      owed += (e.unpaid_present_days || 0) * (e.daily_rate || 0);
      paidTotal += e.paid_total || 0;
    }
    return { endingSoon, overdue, owed, paidTotal };
  }, [rows]);

  const afterSave = (msg) => { setFlash(msg); load(); loadPayments(); setTimeout(() => setFlash(''), 4000); };

  return (
    <>
      <div className="page-header">
        <div>
          <h1>Masa Percobaan</h1>
          <p style={{ margin: '0.25rem 0 0', color: 'var(--ink-3, #6b7280)', fontSize: '0.88rem' }}>
            Karyawan masa percobaan (1 bulan sejak bergabung) dibayar <strong>harian secara tunai</strong>, di luar penggajian.
            Penggajian hanya membayar gaji pokok untuk hari setelah masa percobaan.
          </p>
        </div>
        <div className="form-group" style={{ margin: 0, minWidth: 180 }}>
          <label>Cabang</label>
          <select value={branchId} onChange={(e) => setBranchId(e.target.value)}>
            <option value="">Semua Cabang</option>
            {branches.map((b) => <option key={b.id} value={b.id}>{b.name}</option>)}
          </select>
        </div>
      </div>

      {flash && <div className="card" style={{ marginBottom: '1rem', borderLeft: '4px solid #34a853', background: '#f1f9f3' }}>{flash}</div>}
      {error && <div className="card" style={{ marginBottom: '1rem', borderLeft: '4px solid #d93025', color: '#c5221f' }}>{error}</div>}

      <div style={{ display: 'flex', gap: '0.75rem', flexWrap: 'wrap', marginBottom: '1rem' }}>
        <Tile label="Dalam masa percobaan" value={rows.length} tone="#e0a100" />
        <Tile label="Berakhir ≤ 7 hari" value={stats.endingSoon} hint="Perlu keputusan: tetap / kontrak" tone="#f0a020" />
        <Tile label="Lewat batas" value={stats.overdue} hint="Masa percobaan sudah habis, belum diputuskan" tone="#d93025" />
        <Tile label="Upah belum dibayar" value={rupiah(stats.owed)} hint="Hari hadir yang belum dibayar × upah harian" tone="#1967d2" />
      </div>

      <div className="card" style={{ marginBottom: '1rem', overflowX: 'auto' }}>
        <table>
          <thead>
            <tr>
              <th>Karyawan</th>
              <th>Bergabung</th>
              <th>Berakhir</th>
              <th>Sisa Waktu</th>
              <th title="Selama masa percobaan sampai hari ini">Kehadiran</th>
              <th>Upah Harian</th>
              <th>Sudah Dibayar</th>
              <th>Hari Ini</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {loading ? (
              <tr><td colSpan={9} style={{ textAlign: 'center', color: '#999', padding: '2rem' }}>Memuat...</td></tr>
            ) : rows.length === 0 ? (
              <tr><td colSpan={9} style={{ textAlign: 'center', color: '#999', padding: '2rem' }}>Tidak ada karyawan dalam masa percobaan</td></tr>
            ) : rows.map((e) => (
              <tr key={e.id}>
                <td>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '0.6rem' }}>
                    <PersonAvatar name={e.full_name} facePhotoPath={e.face_photo_path || undefined} photoPath={e.photo_path || undefined} size={36} />
                    <div>
                      <Link to={`/hr/employees/${e.id}`} style={{ fontWeight: 500 }}>{e.full_name}</Link>
                      <div style={{ fontSize: '0.78rem', color: '#8a93a6' }}>
                        <span style={{ fontFamily: 'monospace' }}>{e.employee_code}</span> · {e.position_name} · {e.branch_name}{e.division_name ? ` / ${e.division_name}` : ''}
                      </div>
                    </div>
                  </div>
                </td>
                <td style={{ whiteSpace: 'nowrap' }}>
                  {fmtDate(e.join_date)}
                  <div style={{ fontSize: '0.75rem', color: '#8a93a6' }}>hari ke-{e.days_elapsed} dari {e.total_days}</div>
                </td>
                <td style={{ whiteSpace: 'nowrap' }}>{fmtDate(e.probation_end_date)}</td>
                <td><Progress pct={e.progress_pct} days={e.days_remaining} /></td>
                <td style={{ fontSize: '0.82rem', whiteSpace: 'nowrap' }}>
                  <div><strong>{e.present_days}</strong> hadir{e.late_days > 0 && <span style={{ color: '#b26a00' }}> ({e.late_days} telat)</span>}</div>
                  <div style={{ color: '#8a93a6' }}>
                    {e.absent_days > 0 && <span style={{ color: '#c5221f' }}>{e.absent_days} alpa </span>}
                    {e.leave_days > 0 && <span>{e.leave_days} libur</span>}
                    {e.absent_days === 0 && e.leave_days === 0 && '—'}
                  </div>
                </td>
                <td style={{ whiteSpace: 'nowrap' }}>{e.daily_rate ? rupiah(e.daily_rate) : <span style={{ color: '#c5221f', fontSize: '0.8rem' }}>Belum diatur</span>}</td>
                <td style={{ fontSize: '0.82rem', whiteSpace: 'nowrap' }}>
                  <div><strong>{rupiah(e.paid_total)}</strong> · {e.paid_days} hari</div>
                  <div style={{ color: e.unpaid_present_days > 0 ? '#c5221f' : '#8a93a6' }}>
                    {e.unpaid_present_days > 0 ? `${e.unpaid_present_days} hari hadir belum dibayar` : (e.last_paid_date ? `terakhir ${fmtDate(e.last_paid_date)}` : 'belum ada pembayaran')}
                  </div>
                </td>
                <td style={{ fontSize: '0.82rem', whiteSpace: 'nowrap' }}>
                  <div>{ATT_LABEL[e.today_status] || <span style={{ color: '#8a93a6' }}>Belum absen</span>}</div>
                  {e.paid_today
                    ? <span className="badge" style={{ background: '#e6f4ea', color: '#1e7e34' }}>Sudah dibayar</span>
                    : <button type="button" className="btn btn-primary btn-sm" onClick={() => setPayEmp(e)}>Bayar</button>}
                </td>
                <td>
                  <RowActions items={[
                    { label: 'Bayar tanggal lain…', onClick: () => setPayEmp(e) },
                    { label: 'Riwayat pembayaran', onClick: () => { setHistEmp(e.id); document.getElementById('prob-history')?.scrollIntoView({ behavior: 'smooth' }); } },
                    { label: 'Lihat profil / ubah status', onClick: () => navigate(`/hr/employees/${e.id}`) },
                  ]} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div className="card" id="prob-history" style={{ marginBottom: '1rem', overflowX: 'auto' }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-end', gap: '0.75rem', flexWrap: 'wrap', marginBottom: '0.75rem' }}>
          <div>
            <h2 style={{ fontSize: '1rem', margin: 0 }}>Riwayat Pembayaran Harian</h2>
            <div style={{ fontSize: '0.78rem', color: '#8a93a6' }}>60 hari terakhir</div>
          </div>
          <div style={{ display: 'flex', gap: '0.75rem', alignItems: 'flex-end', flexWrap: 'wrap' }}>
            <div className="form-group" style={{ margin: 0, minWidth: 200 }}>
              <label>Karyawan</label>
              <select value={histEmp} onChange={(e) => setHistEmp(e.target.value)}>
                <option value="">Semua</option>
                {rows.map((e) => <option key={e.id} value={e.id}>{e.full_name}</option>)}
                {(data.ended_recently || []).map((e) => <option key={e.id} value={e.id}>{e.full_name} (selesai)</option>)}
              </select>
            </div>
            <label style={{ display: 'flex', alignItems: 'center', gap: 6, fontSize: '0.85rem', paddingBottom: 8 }}>
              <input type="checkbox" checked={showCancelled} onChange={(e) => setShowCancelled(e.target.checked)} /> Tampilkan yang dibatalkan
            </label>
          </div>
        </div>
        <table>
          <thead>
            <tr>
              <th>Tanggal</th>
              <th>Karyawan</th>
              <th>Cabang</th>
              <th style={{ textAlign: 'right' }}>Nominal</th>
              <th>Kehadiran</th>
              <th>Dibayar oleh</th>
              <th>Catatan</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {payments.length === 0 ? (
              <tr><td colSpan={8} style={{ textAlign: 'center', color: '#999', padding: '1.5rem' }}>Belum ada pembayaran</td></tr>
            ) : payments.map((p) => {
              const cancelled = p.status === 'cancelled';
              return (
                <tr key={p.id} style={cancelled ? { color: '#9aa1ad', textDecoration: 'line-through' } : undefined}>
                  <td style={{ whiteSpace: 'nowrap' }}>{fmtDate(p.pay_date)}</td>
                  <td>{p.employee_name} <span style={{ fontFamily: 'monospace', fontSize: '0.78rem', color: '#8a93a6' }}>{p.employee_code}</span></td>
                  <td>{p.branch_name}</td>
                  <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>{rupiah(p.amount)}</td>
                  <td>
                    {p.attendance_status === 'present' ? null
                      : <span className="badge" style={{ background: '#fdece9', color: '#c5221f' }}>{ATT_LABEL[p.attendance_status] || 'Tanpa absen'}</span>}
                  </td>
                  <td>{p.paid_by_name || '-'}</td>
                  <td style={{ fontSize: '0.82rem' }}>{cancelled ? `Dibatalkan: ${p.cancel_reason}` : (p.note || '')}</td>
                  <td>
                    {!cancelled && approver && (
                      <RowActions items={[{ label: 'Batalkan pembayaran', danger: true, onClick: () => setCancelling(p) }]} />
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      {(data.ended_recently || []).length > 0 && (
        <div className="card" style={{ overflowX: 'auto' }}>
          <h2 style={{ fontSize: '1rem', margin: '0 0 0.75rem' }}>Selesai Masa Percobaan (30 hari terakhir)</h2>
          <table>
            <thead>
              <tr>
                <th>Karyawan</th>
                <th>Cabang</th>
                <th>Bergabung</th>
                <th>Akhir Percobaan</th>
                <th>Status Sekarang</th>
                <th style={{ textAlign: 'right' }}>Total Upah Harian</th>
              </tr>
            </thead>
            <tbody>
              {data.ended_recently.map((e) => (
                <tr key={e.id} style={{ cursor: 'pointer' }} onClick={() => navigate(`/hr/employees/${e.id}`)}>
                  <td>{e.full_name} <span style={{ fontFamily: 'monospace', fontSize: '0.78rem', color: '#8a93a6' }}>{e.employee_code}</span></td>
                  <td>{e.branch_name}</td>
                  <td>{fmtDate(e.join_date)}</td>
                  <td>{fmtDate(e.probation_end_date)}</td>
                  <td>{e.status === 'active' ? TYPE_LABEL[e.employment_type] : (e.status === 'resigned' ? 'Resign' : 'Nonaktif')}</td>
                  <td style={{ textAlign: 'right' }}>{rupiah(e.paid_total)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {payEmp && (
        <PayModal emp={payEmp} today={today} onClose={() => setPayEmp(null)}
          onSaved={() => { const n = payEmp.full_name; setPayEmp(null); afterSave(`Pembayaran ${n} tersimpan.`); }} />
      )}
      {cancelling && (
        <CancelModal payment={cancelling} onClose={() => setCancelling(null)}
          onSaved={() => { setCancelling(null); afterSave('Pembayaran dibatalkan.'); }} />
      )}
    </>
  );
}

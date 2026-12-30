import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import {
  getAttendance, getBranches,
  setAttendanceHalfDay, clearAttendanceHalfDay,
  markAttendanceNoPunch, clearAttendanceNoPunch,
  getAttendanceShiftOptions, setAttendanceServedShift, clearAttendanceServedShift,
  getLeaveTypes, getAttendanceLeaveInfo, markAttendanceAsLeave, releaseAttendanceLeave,
} from '../../api';
import { todayWIB, wibHHMM, wibRFC3339 } from '../../time';
import { StatusChip, SourceBadge, fmtTime } from './AttendanceDashboard';
import { ManualViolationModal } from './PerformanceDashboard';
import { isBranchOperator } from '../../roles';
import RowActions from '../../components/RowActions';

// ── date helpers ──────────────────────────────────────────────────────────────

function toLocalISO(d) {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}
const todayStr = () => todayWIB();

function fmtDate(iso) {
  return new Date(iso + 'T00:00:00').toLocaleDateString('id-ID', { day: 'numeric', month: 'short', year: 'numeric' });
}

// The manager types a WIB wall-clock time (the branch clock), whatever zone the
// browser is in, so it is sent with an explicit +07:00 offset.
const toRFC3339 = (dateIso, timeHHMM) => wibRFC3339(dateIso, timeHHMM);

// HH:MM on the WIB clock from a stored timestamp, for pre-filling a time input.
const timeInputValue = (ts, fallback = '08:00') => wibHHMM(ts, fallback);

const fmtHours = (mins) => (mins / 60).toLocaleString('id-ID', { maximumFractionDigits: 2 });

// ── mark-half-day dialog ────────────────────────────────────────────────────

function HalfDayDialog({ record, onClose, onSaved }) {
  const [type, setType] = useState('late'); // 'late' = datang siang, 'early' = pulang awal
  const [lateTime, setLateTime]   = useState(timeInputValue(record.check_in, '08:00'));
  const [earlyTime, setEarlyTime] = useState(timeInputValue(record.check_out, '17:00'));
  const [note, setNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');

  const dateIso = record.date;

  const submit = async () => {
    if (!note.trim()) { setErr('Catatan koreksi wajib diisi.'); return; }
    setSaving(true); setErr('');
    try {
      const payload = { type, note: note.trim() };
      if (type === 'late') payload.start_time = toRFC3339(dateIso, lateTime);
      else payload.end_time = toRFC3339(dateIso, earlyTime);
      await setAttendanceHalfDay(record.id, payload);
      onSaved();
    } catch (e) {
      setErr(e?.response?.data?.error || 'Gagal menyimpan koreksi setengah hari.');
      setSaving(false);
    }
  };

  return (
    <div style={overlayStyle} onClick={onClose}>
      <div className="card" style={{ maxWidth: '440px', width: '100%' }} onClick={e => e.stopPropagation()}>
        <h3 style={{ marginTop: 0 }}>Tandai Setengah Hari</h3>
        <p style={{ fontSize: '0.85rem', color: '#666', marginTop: '-0.4rem' }}>
          {record.full_name} · {fmtDate(dateIso)}
        </p>

        <label style={labelStyle}>Jenis Setengah Hari</label>
        <div style={{ display: 'flex', gap: '0.4rem' }}>
          {[
            { key: 'late', label: 'Datang Siang' },
            { key: 'early', label: 'Pulang Awal' },
          ].map(o => (
            <button key={o.key} type="button" onClick={() => setType(o.key)}
              className={`btn btn-sm ${type === o.key ? 'btn-primary' : 'btn-secondary'}`}
              style={{ flex: 1 }}>
              {o.label}
            </button>
          ))}
        </div>

        {type === 'late' ? (
          <>
            <label style={labelStyle}>Jam Mulai Kerja</label>
            <input type="time" value={lateTime} onChange={e => setLateTime(e.target.value)} style={{ width: '100%' }} />
            <div style={{ fontSize: '0.75rem', color: '#888', marginTop: '0.25rem' }}>
              Gaji dipotong sesuai jam kerja yang hilang (jam masuk terjadwal → jam mulai ini).
            </div>
          </>
        ) : (
          <>
            <label style={labelStyle}>Jam Pulang</label>
            <input type="time" value={earlyTime} onChange={e => setEarlyTime(e.target.value)} style={{ width: '100%' }} />
            <div style={{ fontSize: '0.75rem', color: '#888', marginTop: '0.25rem' }}>
              Gaji dipotong sesuai jam kerja yang hilang (jam pulang ini → jam pulang terjadwal).
            </div>
          </>
        )}

        <label style={labelStyle}>Catatan Koreksi <span style={{ color: '#c62828' }}>*</span></label>
        <textarea value={note} onChange={e => setNote(e.target.value)} rows={3} style={{ width: '100%' }}
          placeholder="Alasan koreksi (mis. pulang awal karena urusan keluarga)…" />

        {err && <div style={{ color: '#c62828', fontSize: '0.82rem', marginTop: '0.5rem' }}>{err}</div>}

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '0.5rem', marginTop: '1rem' }}>
          <button className="btn btn-secondary" onClick={onClose} disabled={saving}>Batal</button>
          <button className="btn btn-primary" onClick={submit} disabled={saving}>
            {saving ? 'Menyimpan…' : 'Simpan'}
          </button>
        </div>
      </div>
    </div>
  );
}

// ── mark present-without-scan dialog (forgot to check in & out) ──────────────

function NoPunchDialog({ record, onClose, onSaved }) {
  const [note, setNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');

  const submit = async () => {
    if (!note.trim()) { setErr('Catatan koreksi wajib diisi.'); return; }
    setSaving(true); setErr('');
    try {
      await markAttendanceNoPunch(record.id, { note: note.trim() });
      onSaved();
    } catch (e) {
      setErr(e?.response?.data?.error || 'Gagal menyimpan koreksi.');
      setSaving(false);
    }
  };

  return (
    <div style={overlayStyle} onClick={onClose}>
      <div className="card" style={{ maxWidth: '440px', width: '100%' }} onClick={e => e.stopPropagation()}>
        <h3 style={{ marginTop: 0 }}>Tandai Hadir Tanpa Absen</h3>
        <p style={{ fontSize: '0.85rem', color: '#666', marginTop: '-0.4rem' }}>
          {record.full_name} · {fmtDate(record.date)}
        </p>
        <div style={{ fontSize: '0.8rem', color: '#666' }}>
          Karyawan hadir bekerja tetapi lupa absen masuk dan pulang. Hari ini akan dihitung
          hadir (tanpa jam), dan poin evaluasi memakai kebijakan <em>tidak absen masuk &amp; pulang</em>.
        </div>

        <label style={labelStyle}>Catatan Koreksi <span style={{ color: '#c62828' }}>*</span></label>
        <textarea value={note} onChange={e => setNote(e.target.value)} rows={3} style={{ width: '100%' }}
          placeholder="Alasan koreksi (mis. hadir tapi mesin absen error)…" />

        {err && <div style={{ color: '#c62828', fontSize: '0.82rem', marginTop: '0.5rem' }}>{err}</div>}

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '0.5rem', marginTop: '1rem' }}>
          <button className="btn btn-secondary" onClick={onClose} disabled={saving}>Batal</button>
          <button className="btn btn-primary" onClick={submit} disabled={saving}>
            {saving ? 'Menyimpan…' : 'Simpan'}
          </button>
        </div>
      </div>
    </div>
  );
}

// ── mark served-a-different-shift dialog (ganti shift) ──────────────────────

const shiftHours = (s) => {
  const hhmm = (t) => (t || '').slice(0, 5);
  const first = `${hhmm(s.start1)}–${hhmm(s.end1)}`;
  return s.start2 ? `${first}, ${hhmm(s.start2)}–${hhmm(s.end2)}` : first;
};

function ServedShiftDialog({ record, onClose, onSaved }) {
  const [opts, setOpts] = useState(null);   // { shifts, rostered_shift, served_shift_id }
  const [shiftId, setShiftId] = useState('');
  const [note, setNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');

  useEffect(() => {
    getAttendanceShiftOptions(record.id)
      .then(r => setOpts(r.data))
      .catch(() => setErr('Gagal memuat daftar shift.'));
  }, [record.id]);

  const rostered = opts?.rostered_shift || null;
  // The rostered shift is what the day is already judged against; offering it
  // would be a no-op (the server refuses it too).
  const choices = (opts?.shifts || []).filter(s => !rostered || s.id !== rostered.id);

  const submit = async () => {
    if (!shiftId) { setErr('Pilih shift yang dijalani.'); return; }
    if (!note.trim()) { setErr('Catatan koreksi wajib diisi.'); return; }
    setSaving(true); setErr('');
    try {
      await setAttendanceServedShift(record.id, { shift_id: shiftId, note: note.trim() });
      onSaved();
    } catch (e) {
      setErr(e?.response?.data?.error || 'Gagal menyimpan koreksi ganti shift.');
      setSaving(false);
    }
  };

  return (
    <div style={overlayStyle} onClick={onClose}>
      <div className="card" style={{ maxWidth: '460px', width: '100%' }} onClick={e => e.stopPropagation()}>
        <h3 style={{ marginTop: 0 }}>Tandai Ganti Shift</h3>
        <p style={{ fontSize: '0.85rem', color: '#666', marginTop: '-0.4rem' }}>
          {record.full_name} · {fmtDate(record.date)}
        </p>
        <div style={{ fontSize: '0.8rem', color: '#666' }}>
          Karyawan menjalani shift lain dari jadwal, sudah dikomunikasikan ke manajer / penanggung
          jawab, dan menyelesaikan shift tersebut. Kehadiran dinyatakan <strong>sesuai</strong>:
          dinilai terhadap shift yang dijalani, tanpa terlambat / pulang awal / lupa absen, tanpa
          potongan gaji dan tanpa pelanggaran. Jadwal (Rencana Tenaga Kerja) tidak diubah.
        </div>

        <label style={labelStyle}>Shift Terjadwal</label>
        <div style={{ fontSize: '0.85rem' }}>
          {!opts ? '…' : rostered
            ? <>{rostered.name} <span style={{ color: '#888' }}>({shiftHours(rostered)})</span></>
            : <span style={{ color: '#888' }}>Tidak ada shift di jadwal</span>}
        </div>

        <label style={labelStyle}>Shift yang Dijalani <span style={{ color: '#c62828' }}>*</span></label>
        <select value={shiftId} onChange={e => setShiftId(e.target.value)} style={{ width: '100%' }} disabled={!opts}>
          <option value="">{opts ? (choices.length ? '— Pilih shift —' : 'Tidak ada shift lain di cabang ini') : 'Memuat…'}</option>
          {choices.map(s => (
            <option key={s.id} value={s.id}>{s.name} ({s.code}) · {shiftHours(s)}</option>
          ))}
        </select>

        <label style={labelStyle}>Catatan Koreksi <span style={{ color: '#c62828' }}>*</span></label>
        <textarea value={note} onChange={e => setNote(e.target.value)} rows={3} style={{ width: '100%' }}
          placeholder="Mis. tukar shift dengan rekan, sudah lapor ke manajer…" />

        {err && <div style={{ color: '#c62828', fontSize: '0.82rem', marginTop: '0.5rem' }}>{err}</div>}

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '0.5rem', marginTop: '1rem' }}>
          <button className="btn btn-secondary" onClick={onClose} disabled={saving}>Batal</button>
          <button className="btn btn-primary" onClick={submit} disabled={saving || !opts}>
            {saving ? 'Menyimpan…' : 'Simpan'}
          </button>
        </div>
      </div>
    </div>
  );
}

// ── Alpa → Libur: an unrecorded day off, keyed in after the fact ────────────

function ToLeaveDialog({ record, onClose, onSaved }) {
  const [types, setTypes] = useState(null);
  const [info, setInfo] = useState(null);
  const [typeId, setTypeId] = useState('');
  const [doctorNote, setDoctorNote] = useState(false);
  const [note, setNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');
  // Set when the server reports the allowance used up: { can_override, shortfalls }.
  const [overQuota, setOverQuota] = useState(null);

  useEffect(() => {
    getLeaveTypes({ active: 1 }).then(r => setTypes(r.data || [])).catch(() => setTypes([]));
    getAttendanceLeaveInfo(record.id).then(r => setInfo(r.data)).catch(() => setInfo({}));
  }, [record.id]);

  const type = (types || []).find(t => t.id === typeId);
  const backdated = record.date < todayStr();
  // Cuti (uses the monthly allowance) is approved at once for everyone; other
  // types only when the corrector may approve, else they wait in Persetujuan.
  const waits = type && !type.uses_quota && info && !info.can_approve;

  const submit = async () => {
    if (!typeId) { setErr('Pilih jenis libur.'); return; }
    if (!note.trim()) { setErr('Catatan koreksi wajib diisi.'); return; }
    setSaving(true); setErr('');
    try {
      const r = await markAttendanceAsLeave(record.id, {
        leave_type_id: typeId, note: note.trim(), has_doctor_note: doctorNote,
        confirm_over_quota: !!overQuota?.can_override,
      });
      onSaved(r.data?.approved, (r.data?.over_quota || []).length > 0);
    } catch (e) {
      const d = e?.response?.data;
      if (d?.code === 'quota_exceeded') {
        setOverQuota({ can_override: !!d.can_override, shortfalls: d.shortfalls || [] });
        setErr(d.can_override ? '' : d.error);
      } else {
        setErr(d?.error || 'Gagal menyimpan koreksi libur.');
      }
      setSaving(false);
    }
  };

  return (
    <div style={overlayStyle} onClick={onClose}>
      <div className="card" style={{ maxWidth: '460px', width: '100%' }} onClick={e => e.stopPropagation()}>
        <h3 style={{ marginTop: 0 }}>Ubah Alpa ke Libur</h3>
        <p style={{ fontSize: '0.85rem', color: '#666', marginTop: '-0.4rem' }}>
          {record.full_name} · {fmtDate(record.date)}
        </p>
        <div style={{ fontSize: '0.8rem', color: '#666' }}>
          Karyawan ternyata libur pada hari ini tetapi belum tercatat. Dibuat sebagai pengajuan libur satu hari,
          sehingga jatah libur bulanan, evaluasi dan Rencana Tenaga Kerja ikut diperbarui.
        </div>
        {info?.request && (
          <div style={{ ...warnStyle, marginTop: '0.6rem' }}>
            Sudah ada pengajuan {info.request.leave_type_name} ({info.request.status === 'pending' ? 'menunggu persetujuan' : info.request.status})
            {' '}{fmtDate(info.request.start_date)} – {fmtDate(info.request.end_date)}. Putuskan pengajuan itu di Persetujuan.
          </div>
        )}

        <label style={labelStyle}>Jenis Libur <span style={{ color: '#c62828' }}>*</span></label>
        <select value={typeId} onChange={e => { setTypeId(e.target.value); setDoctorNote(false); setOverQuota(null); setErr(""); }} style={{ width: '100%' }} disabled={!types}>
          <option value="">{types ? '— Pilih jenis libur —' : 'Memuat…'}</option>
          {(types || []).map(t => (
            <option key={t.id} value={t.id}>{t.name}{t.uses_quota ? ' (jatah bulanan)' : ''}</option>
          ))}
        </select>
        {type?.requires_doctor_note && (
          <label style={{ display: 'flex', alignItems: 'center', gap: '0.35rem', fontSize: '0.82rem', marginTop: '0.5rem' }}>
            <input type="checkbox" checked={doctorNote} onChange={e => setDoctorNote(e.target.checked)} />
            Ada surat dokter
          </label>
        )}
        {type?.uses_quota && (
          <div style={hintStyle}>Memakai jatah libur bulanan (Sabtu/Minggu = 2 hari). Bila jatah tidak cukup, dapat disimpan melebihi jatah dengan konfirmasi selama periode gaji belum ditutup.</div>
        )}
        {waits && (
          <div style={hintStyle}>Jenis ini perlu persetujuan manajer — hari tetap Alpa sampai pengajuannya disetujui.</div>
        )}
        {backdated && (
          <div style={{ ...warnStyle, marginTop: '0.6rem' }}>
            Tanggal sudah lewat: tercatat sebagai pengajuan <strong>MUNDUR TANGGAL</strong>. Slip gaji yang sudah dibuat
            untuk periode ini perlu dibuat ulang.
          </div>
        )}

        <label style={labelStyle}>Catatan Koreksi <span style={{ color: '#c62828' }}>*</span></label>
        <textarea value={note} onChange={e => setNote(e.target.value)} rows={3} style={{ width: '100%' }}
          placeholder="Mis. libur sudah izin ke manajer, lupa dicatat…" />

        {overQuota?.can_override && (
          <div style={{ ...warnStyle, marginTop: '0.6rem' }}>
            <strong>Karyawan tidak punya sisa jatah libur.</strong>
            {overQuota.shortfalls.map(s => (
              <div key={s.month}>
                Periode {fmtDate(s.period_start)} – {fmtDate(s.period_end)}: sisa {Math.max(s.quota_days - s.used_days, 0)} hari,
                dibutuhkan {s.needed_days} hari → melebihi jatah {s.over_days} hari.
              </div>
            ))}
            Koreksi tetap dapat disimpan agar data sesuai kejadian di lapangan. Kelebihan dicatat di log dan dinilai saat
            evaluasi (jumlah hari masuk, sisa jatah tidak diuangkan). Bila ini tukar hari libur, batalkan juga libur
            di tanggal semula (Batalkan Libur (Masuk Kerja)) agar jatah kembali seimbang.
          </div>
        )}
        {err && <div style={{ color: '#c62828', fontSize: '0.82rem', marginTop: '0.5rem' }}>{err}</div>}

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '0.5rem', marginTop: '1rem' }}>
          <button className="btn btn-secondary" onClick={onClose} disabled={saving}>Batal</button>
          <button className="btn btn-primary" onClick={submit} disabled={saving || !types || !!info?.request || (overQuota && !overQuota.can_override)}>
            {saving ? 'Menyimpan…' : overQuota?.can_override ? 'Simpan Melebihi Jatah' : 'Simpan'}
          </button>
        </div>
      </div>
    </div>
  );
}

// ── Libur → Masuk kerja: planned leave, but the employee came in ────────────

function ReleaseLeaveDialog({ record, onClose, onSaved }) {
  const [info, setInfo] = useState(null);
  const [note, setNote] = useState('');
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');

  useEffect(() => {
    getAttendanceLeaveInfo(record.id).then(r => setInfo(r.data)).catch(() => setErr('Gagal memuat data libur.'));
  }, [record.id]);

  const lr = info?.request?.status === 'approved' ? info.request : null;
  const d = record.date;
  const effect = !lr ? null
    : lr.start_date === lr.end_date ? 'Pengajuan libur satu hari ini dibatalkan.'
    : d === lr.start_date ? `Libur menjadi ${fmtDate(nextDay(d))} – ${fmtDate(lr.end_date)}.`
    : d === lr.end_date ? `Libur menjadi ${fmtDate(lr.start_date)} – ${fmtDate(prevDay(d))}.`
    : `Libur dipisah menjadi ${fmtDate(lr.start_date)} – ${fmtDate(prevDay(d))} dan ${fmtDate(nextDay(d))} – ${fmtDate(lr.end_date)}.`;

  const submit = async () => {
    if (!note.trim()) { setErr('Catatan koreksi wajib diisi.'); return; }
    setSaving(true); setErr('');
    try {
      const r = await releaseAttendanceLeave(record.id, { note: note.trim() });
      onSaved(r.data?.day_status);
    } catch (e) {
      setErr(e?.response?.data?.error || 'Gagal membatalkan libur.');
      setSaving(false);
    }
  };

  return (
    <div style={overlayStyle} onClick={onClose}>
      <div className="card" style={{ maxWidth: '460px', width: '100%' }} onClick={e => e.stopPropagation()}>
        <h3 style={{ marginTop: 0 }}>Batalkan Libur (Masuk Kerja)</h3>
        <p style={{ fontSize: '0.85rem', color: '#666', marginTop: '-0.4rem' }}>
          {record.full_name} · {fmtDate(record.date)}
        </p>
        <div style={{ fontSize: '0.8rem', color: '#666' }}>
          Libur sudah direncanakan, tetapi karyawan tetap masuk karena rencana berubah. Hanya hari ini yang
          dikembalikan; hari libur lainnya tetap.
        </div>

        <label style={labelStyle}>Libur Saat Ini</label>
        <div style={{ fontSize: '0.85rem' }}>
          {!info ? '…' : lr
            ? <>{lr.leave_type_name} · {fmtDate(lr.start_date)} – {fmtDate(lr.end_date)} ({lr.day_count} hari)</>
            : <span style={{ color: '#888' }}>Tidak ada pengajuan libur — status hari ini saja yang dikembalikan.</span>}
        </div>
        {effect && <div style={hintStyle}>{effect}{lr.uses_quota ? ' Jatah libur 1 hari dikembalikan.' : ''}</div>}

        {info && (info.has_punch ? (
          <div style={hintStyle}>Ada absen di hari ini — kehadiran dinilai dari absen tersebut.</div>
        ) : (
          <div style={{ ...warnStyle, marginTop: '0.6rem' }}>
            Tidak ada absen di hari ini{record.date < todayStr() ? ', jadi hari ini akan tercatat Alpa' : ''}.
            Bila karyawan hadir tetapi lupa absen, lanjutkan dengan <em>Tandai Hadir (Lupa Absen)</em>.
          </div>
        ))}

        <label style={labelStyle}>Catatan Koreksi <span style={{ color: '#c62828' }}>*</span></label>
        <textarea value={note} onChange={e => setNote(e.target.value)} rows={3} style={{ width: '100%' }}
          placeholder="Mis. rencana tenaga kerja berubah, diminta masuk oleh manajer…" />

        {err && <div style={{ color: '#c62828', fontSize: '0.82rem', marginTop: '0.5rem' }}>{err}</div>}

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '0.5rem', marginTop: '1rem' }}>
          <button className="btn btn-secondary" onClick={onClose} disabled={saving}>Batal</button>
          <button className="btn btn-primary" onClick={submit} disabled={saving || !info}>
            {saving ? 'Menyimpan…' : 'Simpan'}
          </button>
        </div>
      </div>
    </div>
  );
}

const shiftDay = (iso, n) => { const d = new Date(iso + 'T00:00:00'); d.setDate(d.getDate() + n); return toLocalISO(d); };
const nextDay = (iso) => shiftDay(iso, 1);
const prevDay = (iso) => shiftDay(iso, -1);
const hintStyle = { fontSize: '0.75rem', color: '#888', marginTop: '0.35rem' };
const warnStyle = { fontSize: '0.78rem', background: '#fff8e1', color: '#8a5a00', padding: '0.45rem 0.6rem', borderRadius: '6px' };

const overlayStyle = {
  position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.4)',
  display: 'flex', alignItems: 'center', justifyContent: 'center', padding: '1rem', zIndex: 100,
};
const labelStyle = { display: 'block', fontSize: '0.8rem', fontWeight: 600, color: '#444', margin: '0.75rem 0 0.25rem' };

// ── main page ───────────────────────────────────────────────────────────────

export default function AttendanceCorrections() {
  const monthAgo = () => { const d = new Date(todayWIB() + 'T00:00:00'); d.setDate(d.getDate() - 30); return toLocalISO(d); };

  const [dateFrom, setDateFrom]   = useState(monthAgo());
  const [dateTo, setDateTo]       = useState(todayStr());
  const [branchId, setBranchId]   = useState('');
  // Branch operators correct attendance but do not reach employee profiles or
  // performance penalties, and their list is already one branch.
  const operator = isBranchOperator();
  const [search, setSearch]       = useState('');
  const [statusFilter, setStatusFilter] = useState(''); // '', 'present', 'absent'
  const [halfDayOnly, setHalfDayOnly] = useState(false);
  const [branches, setBranches]   = useState([]);
  const [rows, setRows]           = useState([]);
  const [loading, setLoading]     = useState(false);
  const [msg, setMsg]             = useState('');
  const [dialogRec, setDialogRec] = useState(null);   // half-day dialog
  const [noPunchRec, setNoPunchRec] = useState(null); // present-no-punch dialog
  const [servedRec, setServedRec] = useState(null);   // served-shift (ganti shift) dialog
  const [toLeaveRec, setToLeaveRec] = useState(null); // Alpa → Libur dialog
  const [releaseRec, setReleaseRec] = useState(null); // Libur → Masuk kerja dialog
  const [penaltyRec, setPenaltyRec] = useState(null); // manual-penalty modal
  const [busyId, setBusyId]       = useState('');
  const [page, setPage]           = useState(1);
  const [total, setTotal]         = useState(0);
  const PAGE_SIZE = 50;
  const pageCount = Math.max(1, Math.ceil(total / PAGE_SIZE));

  useEffect(() => { getBranches().then(r => setBranches(r.data || [])).catch(() => {}); }, []);

  const load = (toPage = page) => {
    setLoading(true); setMsg('');
    const params = { date_from: dateFrom, date_to: dateTo, page: toPage, page_size: PAGE_SIZE };
    if (statusFilter)   params.status = statusFilter;
    if (branchId)       params.branch_id = branchId;
    if (search.trim())  params.search = search.trim();
    if (halfDayOnly)    params.half_day_only = 'true';
    getAttendance(params)
      .then(r => { setRows(r.data?.data || []); setTotal(r.data?.total || 0); })
      .catch(() => setMsg('Gagal memuat data kehadiran'))
      .finally(() => setLoading(false));
  };

  // Filters (other than free-text search, which applies on Enter/button) reset to
  // the first page and reload.
  // eslint-disable-next-line react-hooks/exhaustive-deps, react-hooks/set-state-in-effect
  useEffect(() => { setPage(1); load(1); }, [dateFrom, dateTo, branchId, statusFilter, halfDayOnly]);

  const goToPage = (p) => { setPage(p); load(p); };

  const onSaved = () => { setDialogRec(null); setMsg('Koreksi setengah hari disimpan.'); load(); };
  const onNoPunchSaved = () => { setNoPunchRec(null); setMsg('Koreksi hadir tanpa absen disimpan.'); load(); };
  const onServedSaved = () => { setServedRec(null); setMsg('Koreksi ganti shift disimpan — kehadiran dinyatakan sesuai.'); load(); };
  const onToLeaveSaved = (approved, overQuota) => {
    setToLeaveRec(null);
    setMsg(approved
      ? (overQuota
        ? 'Hari diubah menjadi Tukar Libur MELEBIHI JATAH — kelebihannya tercatat dan dinilai saat evaluasi.'
        : 'Hari diubah menjadi libur — jatah libur, evaluasi dan Rencana Tenaga Kerja diperbarui.')
      : 'Pengajuan libur dibuat dan menunggu persetujuan manajer; hari tetap Alpa sampai disetujui.');
    load();
  };
  const onReleaseSaved = (dayStatus) => {
    setReleaseRec(null);
    setMsg(dayStatus === 'absent'
      ? 'Libur dibatalkan untuk hari ini. Tidak ada absen, jadi tercatat Alpa — gunakan Tandai Hadir (Lupa Absen) bila karyawan hadir.'
      : 'Libur dibatalkan untuk hari ini — karyawan tercatat masuk kerja; hari libur lainnya tetap.');
    load();
  };

  const handleClear = async (rec) => {
    setBusyId(rec.id); setMsg('');
    try {
      if (rec.served_shift_id) {
        await clearAttendanceServedShift(rec.id);
        setMsg('Koreksi ganti shift dibatalkan (dinilai kembali dengan shift terjadwal).');
      } else if (rec.is_half_day) {
        await clearAttendanceHalfDay(rec.id);
        setMsg('Koreksi setengah hari dibatalkan.');
      } else if (rec.is_no_punch) {
        await clearAttendanceNoPunch(rec.id);
        setMsg('Koreksi hadir tanpa absen dibatalkan (ditandai absen).');
      }
      load();
    } catch {
      setMsg('Gagal membatalkan koreksi.');
    } finally {
      setBusyId('');
    }
  };

  return (
    <>
      <div className="page-header">
        <h1>Koreksi Kehadiran</h1>
        <Link to="/hr/attendance" className="btn btn-secondary">← Absensi</Link>
      </div>

      <p style={{ color: '#666', fontSize: '0.88rem', marginTop: '-0.5rem', maxWidth: '820px' }}>
        Koreksi manual tanpa persetujuan. Tandai <strong>setengah hari</strong> (datang siang / pulang
        awal) — gaji dipotong sesuai jam kerja yang hilang dan poin evaluasi memakai kebijakan setengah
        hari. Atau tandai karyawan yang hadir tetapi <strong>lupa absen masuk &amp; pulang</strong>
        (pilih status <em>Absen</em> untuk menemukannya). Tandai <strong>ganti shift</strong> bila karyawan
        menjalani shift lain dari jadwal dengan sepengetahuan manajer — kehadiran dinyatakan sesuai, tanpa sanksi.
        Perubahan libur setelah tanggalnya: <strong>Ubah ke Libur</strong> untuk hari Alpa yang ternyata libur,
        dan <strong>Batalkan Libur (Masuk Kerja)</strong> bila karyawan tetap masuk di hari yang direncanakan libur
        (pilih status <em>Libur</em>). Jatah libur dan Rencana Tenaga Kerja ikut diperbarui.
      </p>

      <div className="card" style={{ marginBottom: '1rem' }}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.6rem', alignItems: 'flex-end' }}>
          <div>
            <label style={{ fontSize: '0.75rem', color: '#888', display: 'block' }}>Dari</label>
            <input type="date" value={dateFrom} max={dateTo} onChange={e => setDateFrom(e.target.value)} />
          </div>
          <div>
            <label style={{ fontSize: '0.75rem', color: '#888', display: 'block' }}>Sampai</label>
            <input type="date" value={dateTo} min={dateFrom} max={todayStr()} onChange={e => setDateTo(e.target.value)} />
          </div>
          {!operator && (
            <select value={branchId} onChange={e => setBranchId(e.target.value)} style={{ fontSize: '0.85rem' }}>
              <option value="">Semua Cabang</option>
              {branches.map(b => <option key={b.id} value={b.id}>{b.name}</option>)}
            </select>
          )}
          <select value={statusFilter} onChange={e => setStatusFilter(e.target.value)} style={{ fontSize: '0.85rem' }}>
            <option value="">Semua Status</option>
            <option value="present">Hadir</option>
            <option value="absent">Absen</option>
            <option value="leave">Libur</option>
          </select>
          <input
            value={search}
            onChange={e => setSearch(e.target.value)}
            onKeyDown={e => { if (e.key === 'Enter') goToPage(1); }}
            placeholder="Cari nama / kode…"
            style={{ fontSize: '0.85rem', minWidth: '160px' }}
          />
          <label style={{ display: 'flex', alignItems: 'center', gap: '0.3rem', fontSize: '0.82rem' }}>
            <input type="checkbox" checked={halfDayOnly} onChange={e => setHalfDayOnly(e.target.checked)} />
            Hanya setengah hari
          </label>
          <button onClick={() => goToPage(1)} className="btn btn-primary btn-sm">Terapkan</button>
        </div>
        {msg && (
          <div style={{ marginTop: '0.75rem', background: '#e8f5e9', color: '#1b5e20', padding: '0.5rem 0.75rem', borderRadius: '6px', fontSize: '0.85rem' }}>
            {msg}
          </div>
        )}
      </div>

      <div className="card" style={{ padding: 0, overflowX: 'auto' }}>
        <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '0.85rem' }}>
          <thead>
            <tr style={{ background: '#fafafa', textAlign: 'left' }}>
              <th style={thStyle}>Karyawan</th>
              <th style={thStyle}>Tanggal</th>
              <th style={thStyle}>Cabang</th>
              <th style={thStyle}>Masuk</th>
              <th style={thStyle}>Pulang</th>
              <th style={thStyle}>Status</th>
              <th style={{ ...thStyle, textAlign: 'right' }}>Aksi</th>
            </tr>
          </thead>
          <tbody>
            {loading ? (
              <tr><td colSpan={7} style={{ textAlign: 'center', padding: '2rem', color: '#aaa' }}>Memuat…</td></tr>
            ) : rows.length === 0 ? (
              <tr><td colSpan={7} style={{ textAlign: 'center', padding: '2rem', color: '#aaa' }}>Tidak ada data untuk filter ini.</td></tr>
            ) : rows.map(r => (
              <tr key={r.id} style={{ borderTop: '1px solid #f0f0f0', background: r.is_half_day ? '#fffbe9' : '#fff' }}>
                <td style={tdStyle}>
                  {operator ? (
                    <span style={{ fontWeight: 600, color: '#1a1a2e' }}>{r.full_name}</span>
                  ) : (
                    <Link to={`/hr/employees/${r.employee_id}`} style={{ fontWeight: 600, color: '#1a1a2e', textDecoration: 'none' }}>
                      {r.full_name}
                    </Link>
                  )}
                  <div style={{ fontSize: '0.72rem', color: '#999', fontFamily: 'monospace' }}>{r.employee_code}</div>
                </td>
                <td style={tdStyle}>{fmtDate(r.date)}</td>
                <td style={tdStyle}>{r.branch_name}</td>
                <td style={tdStyle}>
                  {fmtTime(r.check_in) || <span style={{ color: '#ccc' }}>—</span>}
                  {r.check_in && <div style={{ marginTop: '0.15rem' }}><SourceBadge source={r.check_in_source} /></div>}
                </td>
                <td style={tdStyle}>
                  {fmtTime(r.check_out) || <span style={{ color: '#ccc' }}>—</span>}
                  {r.check_out && <div style={{ marginTop: '0.15rem' }}><SourceBadge source={r.check_out_source} /></div>}
                </td>
                <td style={tdStyle}>
                  {r.served_shift_id ? (
                    <span title={r.note ? `Catatan: ${r.note}` : undefined}
                      style={{ background: '#e8f5e9', color: '#1b5e20', padding: '0.15rem 0.5rem', borderRadius: '4px', fontWeight: 700, fontSize: '0.76rem' }}>
                      Ganti Shift · {r.served_shift_name}{r.rostered_shift_name ? ` (jadwal: ${r.rostered_shift_name})` : ''}
                    </span>
                  ) : r.is_half_day ? (
                    <span style={{ background: '#fff4e5', color: '#c05621', padding: '0.15rem 0.5rem', borderRadius: '4px', fontWeight: 700, fontSize: '0.76rem' }}>
                      Setengah Hari ({r.half_day_type === 'early' ? 'Pulang Awal' : 'Datang Siang'}) · {fmtHours(r.half_day_lost_minutes)} jam hilang
                    </span>
                  ) : r.is_no_punch ? (
                    <span style={{ background: '#ede7f6', color: '#5e35b1', padding: '0.15rem 0.5rem', borderRadius: '4px', fontWeight: 700, fontSize: '0.76rem' }}>
                      Hadir Tanpa Absen
                    </span>
                  ) : r.is_leave_punch ? (
                    <span title="Karyawan absen di hari libur yang sudah disetujui. Status tetap libur; tinjau di Penyesuaian Evaluasi."
                      style={{ background: '#e3f2fd', color: '#1565c0', padding: '0.15rem 0.5rem', borderRadius: '4px', fontWeight: 700, fontSize: '0.76rem' }}>
                      Absen saat Libur
                    </span>
                  ) : r.no_shift ? (
                    <span title="Tidak ada shift di jadwal hari ini, jadi tidak dinilai terlambat atau pulang awal. Atur shiftnya di Rencana Tenaga Kerja."
                      style={{ background: '#f1f3f5', color: '#495057', padding: '0.15rem 0.5rem', borderRadius: '4px', fontWeight: 700, fontSize: '0.76rem' }}>
                      Tanpa Shift
                    </span>
                  ) : r.is_late ? (
                    <span style={{ background: '#fdecea', color: '#c62828', padding: '0.15rem 0.5rem', borderRadius: '4px', fontWeight: 600, fontSize: '0.76rem' }}>
                      Terlambat {r.late_minutes} mnt
                    </span>
                  ) : r.is_early_leave ? (
                    <span style={{ background: '#fdecea', color: '#c62828', padding: '0.15rem 0.5rem', borderRadius: '4px', fontWeight: 600, fontSize: '0.76rem' }}>
                      Pulang Awal {r.early_leave_minutes} mnt
                    </span>
                  ) : (
                    <StatusChip status={r.status} swap={r.is_leave_swap} />
                  )}
                </td>
                <td style={{ ...tdStyle, textAlign: 'right', whiteSpace: 'nowrap' }}>
                  <RowActions label={`Aksi untuk ${r.full_name || 'catatan ini'}`} disabled={busyId === r.id} items={[
                    (r.served_shift_id || r.is_half_day || r.is_no_punch)
                      ? { label: 'Batalkan Koreksi', onClick: () => handleClear(r) }
                      : r.status === 'absent' ? { label: 'Tandai Hadir (Lupa Absen)', onClick: () => setNoPunchRec(r) }
                      : r.status === 'present' ? { label: 'Tandai Setengah Hari', onClick: () => setDialogRec(r) }
                      : null,
                    !r.served_shift_id && (r.status === 'present' || r.status === 'absent') && {
                      label: 'Ganti Shift', onClick: () => setServedRec(r),
                      title: 'Karyawan menjalani shift lain dari jadwal (sudah dikomunikasikan) — kehadiran sesuai, tanpa sanksi',
                    },
                    r.status === 'absent' && !r.check_in && !r.check_out && !r.served_shift_id && !r.is_no_punch && {
                      label: 'Ubah ke Libur', onClick: () => setToLeaveRec(r),
                      title: 'Hari Alpa ini ternyata libur yang belum tercatat',
                    },
                    r.status === 'leave' && {
                      label: 'Batalkan Libur (Masuk Kerja)', onClick: () => setReleaseRec(r),
                      title: 'Libur sudah direncanakan, tetapi karyawan tetap masuk',
                    },
                    !operator && { label: '+ Pelanggaran', onClick: () => setPenaltyRec(r) },
                  ]} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {total > 0 && (
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '0.75rem', marginTop: '0.75rem', flexWrap: 'wrap' }}>
          <div style={{ fontSize: '0.82rem', color: '#888' }}>
            {(() => {
              const start = (page - 1) * PAGE_SIZE + 1;
              const end = Math.min(page * PAGE_SIZE, total);
              return `Menampilkan ${start}–${end} dari ${total} data`;
            })()}
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '0.4rem' }}>
            <button className="btn btn-secondary btn-sm" disabled={loading || page <= 1} onClick={() => goToPage(page - 1)}>
              ← Sebelumnya
            </button>
            <span style={{ fontSize: '0.82rem', color: '#666' }}>Hal. {page} / {pageCount}</span>
            <button className="btn btn-secondary btn-sm" disabled={loading || page >= pageCount} onClick={() => goToPage(page + 1)}>
              Berikutnya →
            </button>
          </div>
        </div>
      )}

      {dialogRec && (
        <HalfDayDialog record={dialogRec} onClose={() => setDialogRec(null)} onSaved={onSaved} />
      )}
      {noPunchRec && (
        <NoPunchDialog record={noPunchRec} onClose={() => setNoPunchRec(null)} onSaved={onNoPunchSaved} />
      )}
      {servedRec && (
        <ServedShiftDialog record={servedRec} onClose={() => setServedRec(null)} onSaved={onServedSaved} />
      )}
      {toLeaveRec && (
        <ToLeaveDialog record={toLeaveRec} onClose={() => setToLeaveRec(null)} onSaved={onToLeaveSaved} />
      )}
      {releaseRec && (
        <ReleaseLeaveDialog record={releaseRec} onClose={() => setReleaseRec(null)} onSaved={onReleaseSaved} />
      )}
      {penaltyRec && (
        <ManualViolationModal
          presetEmployee={{ id: penaltyRec.employee_id, label: `${penaltyRec.full_name} (${penaltyRec.employee_code})` }}
          presetDate={penaltyRec.date}
          onClose={() => setPenaltyRec(null)}
          onSaved={() => { setPenaltyRec(null); setMsg('Pelanggaran manual disimpan.'); }}
        />
      )}
    </>
  );
}

const thStyle = { padding: '0.6rem 0.85rem', fontSize: '0.72rem', color: '#888', textTransform: 'uppercase', letterSpacing: '0.04em', fontWeight: 700 };
const tdStyle = { padding: '0.6rem 0.85rem', verticalAlign: 'top' };

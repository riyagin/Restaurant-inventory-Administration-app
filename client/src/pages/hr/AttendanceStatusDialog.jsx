import { useCallback, useEffect, useState } from 'react';
import {
  getAttendanceStatusHistory, createAttendanceStatusRequest, cancelAttendanceStatusRequest,
} from '../../api';
import { todayWIB, wibHHMM } from '../../time';
import { StatusChip, SourceBadge, fmtTime } from './AttendanceDashboard';
import ToLeaveDialog from './ToLeaveDialog';
import PersonAvatar from '../../components/PersonAvatar';

// Riwayat Kehadiran + Ubah Status (attendance dashboard).
//
// The days that need fixing here are the ones with nothing to correct — no
// punch, or reconciled Alpa — so the day's status is set directly: Hadir,
// Terlambat (actual arrival time), Hadir Tanpa Absen, Alpa, or Libur (a leave
// request, as in Koreksi Kehadiran). The day's shift can be set at the same
// time, or on its own: a past day's roster is otherwise read-only, and a day
// without a shift is never judged late. A superuser's change applies at once;
// anyone else's waits in Persetujuan (GET/POST /api/hr/attendance-status-requests).

const PERMIT_LABELS = { late_arrival: 'Izin masuk siang', early_departure: 'Izin pulang awal', off_site: 'Dinas luar' };

const KINDS = [
  { key: 'present',  label: 'Hadir',             hint: 'Hadir dengan jam masuk (dan pulang) yang diisi manual.' },
  { key: 'late',     label: 'Terlambat',         hint: 'Isi jam kedatangan sebenarnya. Keterlambatan dihitung dari jam mulai shift.' },
  { key: 'no_punch', label: 'Hadir Tanpa Absen', hint: 'Hadir tetapi lupa absen masuk & pulang — tanpa jam, poin memakai kebijakan tidak absen masuk & pulang.' },
  { key: 'absent',   label: 'Alpa',              hint: 'Tidak hadir tanpa keterangan. Jam masuk/pulang dihapus.' },
  { key: 'shift',    label: 'Atur Shift Saja',   hint: 'Status dan jam tetap; hari ini dinilai ulang terhadap shift yang dipilih.' },
];
const KIND_LABEL = Object.fromEntries(KINDS.map(k => [k.key, k.label]));

const fmtDay = (iso) => new Date(`${iso}T00:00:00`).toLocaleDateString('id-ID', { weekday: 'short', day: '2-digit', month: 'short' });
const fmtLongDay = (iso) => new Date(`${iso}T00:00:00`).toLocaleDateString('id-ID', { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });
const shiftDays = (iso, n) => {
  const d = new Date(`${iso}T00:00:00Z`);
  d.setUTCDate(d.getUTCDate() + n);
  return d.toISOString().slice(0, 10);
};
const shiftEnd = (s) => s.end2 || s.end1;
const shiftLabel = (s) => `${s.name} (${s.code}) · ${s.start1}–${shiftEnd(s)}`;
const minutesOf = (hhmm) => { const [h, m] = hhmm.split(':').map(Number); return h * 60 + m; };

function historyNotes(d) {
  const notes = [];
  if (d.is_late) notes.push({ text: `Terlambat ${d.late_minutes} mnt`, warn: true });
  if (d.is_early_leave) notes.push({ text: `Pulang awal ${d.early_leave_minutes} mnt`, warn: true });
  if (d.is_missing_checkin) notes.push({ text: 'Tidak absen masuk', warn: true });
  if (d.is_missing_checkout) notes.push({ text: 'Tidak absen pulang', warn: true });
  if (d.is_no_punch) notes.push({ text: 'Hadir tanpa absen', warn: true });
  if (d.is_half_day) notes.push({ text: 'Setengah hari', warn: true });
  if (d.served_shift) notes.push({ text: 'Ganti shift' });
  if (d.alpha === 'quota') notes.push({ text: 'Alpha — memakai jatah libur', warn: true });
  if (d.alpha === 'unpaid') notes.push({ text: 'Alpha — tidak dibayar', warn: true });
  if (d.leave_type) notes.push({ text: d.leave_type });
  if (d.closed_reason) notes.push({ text: `Cabang tutup: ${d.closed_reason}` });
  if (d.excused_by) notes.push({ text: PERMIT_LABELS[d.excused_by] || d.excused_by });
  if (d.status === 'present' && !d.shift) notes.push({ text: 'Tanpa shift — tidak dinilai terlambat', warn: true });
  return notes;
}

function pendingText(p) {
  const times = p.check_in ? ` ${fmtTime(p.check_in)}${p.check_out ? `–${fmtTime(p.check_out)}` : ''}` : '';
  return `${KIND_LABEL[p.kind] || p.kind}${times}${p.shift_name ? ` · shift ${p.shift_name}` : ''}`;
}

// Opens the employee's Riwayat Kehadiran dialog (view + change a day's status).
export function HistoryButton({ onClick, emphasis }) {
  return (
    <button type="button" onClick={onClick}
      className={`btn btn-sm ${emphasis ? 'btn-primary' : 'btn-secondary'}`}
      title="Lihat riwayat kehadiran dan ubah status hari yang tidak punya data absen"
      style={{ padding: '0.15rem 0.55rem', fontSize: '0.75rem' }}>
      Riwayat{emphasis ? ' / Ubah Status' : ''}
    </button>
  );
}

// A day's change waiting for approval, under its status.
export function PendingNote({ p }) {
  return (
    <div style={{ marginTop: '0.2rem', fontSize: '0.74rem', color: '#8a5a00' }} title={p.reason}>
      Menunggu: <strong>{pendingText(p)}</strong>
    </div>
  );
}

// ── the change form ─────────────────────────────────────────────────────────

// Exported for the employee page's Absensi tab, which edits the same days.
export function ChangeStatusForm({ employee, day, shifts, applyDirectly, onClose, onSaved, onPickLeave }) {
  const current = day.status || '';
  const initialKind = current === 'absent' || !current ? 'present' : 'late';
  const [kind, setKind] = useState(initialKind);
  const [shiftId, setShiftId] = useState(day.shift_id || '');
  const shift = shifts.find(s => s.id === shiftId) || null;
  const defaultIn = (k, s) => (day.check_in ? wibHHMM(day.check_in, '') : (k === 'present' && s ? s.start1 : ''));
  const defaultOut = (s) => (day.check_out ? wibHHMM(day.check_out, '') : (s ? shiftEnd(s) : ''));
  const [checkIn, setCheckIn] = useState(() => defaultIn(initialKind, shift));
  const [checkOut, setCheckOut] = useState(() => defaultOut(shift));
  const [timesTouched, setTimesTouched] = useState(false);
  const [reason, setReason] = useState('');
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState('');

  const withTimes = kind === 'present' || kind === 'late';
  const backdated = day.date < todayWIB();
  const shiftChanged = shiftId !== (day.shift_id || '');
  // Libur goes through a leave request; it needs the Alpa record it replaces.
  const canLeave = day.record_id && current === 'absent' && !day.check_in && !day.check_out;

  const pickKind = (k) => {
    setKind(k); setErr('');
    if (!timesTouched) { setCheckIn(defaultIn(k, shift)); setCheckOut(defaultOut(shift)); }
  };
  const pickShift = (id) => {
    setShiftId(id); setErr('');
    const s = shifts.find(x => x.id === id) || null;
    if (!timesTouched) { setCheckIn(defaultIn(kind, s)); setCheckOut(defaultOut(s)); }
  };

  let lateHint = null;
  if (withTimes && checkIn && shift) {
    const diff = minutesOf(checkIn) - minutesOf(shift.start1);
    lateHint = diff > 0
      ? { warn: kind === 'present', text: `${diff} menit setelah jam mulai shift (${shift.start1}) — dinilai terlambat bila melewati toleransi.` }
      : { warn: kind === 'late', text: `Tidak melewati jam mulai shift (${shift.start1}) — dinilai tepat waktu.` };
  }

  const submit = async () => {
    if (withTimes && !checkIn) { setErr('Jam masuk wajib diisi.'); return; }
    if (kind === 'shift' && (!shiftId || !shiftChanged)) { setErr('Pilih shift yang berbeda dari jadwal saat ini.'); return; }
    if (!reason.trim()) { setErr('Alasan perubahan wajib diisi.'); return; }
    setSaving(true); setErr('');
    try {
      const payload = { employee_id: employee.id, date: day.date, kind, reason: reason.trim() };
      if (withTimes) { payload.check_in = checkIn; payload.check_out = checkOut || ''; }
      if (shiftId && (shiftChanged || kind === 'shift')) payload.shift_id = shiftId;
      const r = await createAttendanceStatusRequest(payload);
      onSaved(r.data?.applied);
    } catch (e) {
      setErr(e?.response?.data?.error || 'Gagal menyimpan perubahan status.');
      setSaving(false);
    }
  };

  const kinds = KINDS.filter(k => !(k.key === 'absent' && current === 'absent' && !day.check_in && !day.check_out));

  return (
    <div style={{ ...overlay, zIndex: 105 }} onClick={onClose}>
      <div className="card" style={{ maxWidth: 480, width: '100%', maxHeight: '92vh', overflowY: 'auto' }} onClick={e => e.stopPropagation()}>
        <h3 style={{ marginTop: 0 }}>Ubah Status Kehadiran</h3>
        <p style={{ fontSize: '0.85rem', color: '#666', marginTop: '-0.4rem' }}>
          {employee.full_name} · {fmtLongDay(day.date)}
          <br />Saat ini:{' '}
          {current === 'present' ? <strong style={{ color: '#2e7d32' }}>Hadir</strong>
            : current ? <StatusChip status={current} swap={day.is_leave_swap} />
            : <span style={{ color: '#889' }}>tidak ada catatan</span>}
          {day.shift ? <> · shift {day.shift}</> : <> · <span style={{ color: '#a06800' }}>tanpa shift</span></>}
        </p>

        <label style={label}>Status Baru</label>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.35rem' }}>
          {kinds.map(k => (
            <button key={k.key} type="button" onClick={() => pickKind(k.key)}
              className={`btn btn-sm ${kind === k.key ? 'btn-primary' : 'btn-secondary'}`}>
              {k.label}
            </button>
          ))}
          {canLeave && (
            <button type="button" className="btn btn-sm btn-secondary" onClick={onPickLeave}
              title="Hari Alpa ini ternyata libur — dibuat sebagai pengajuan libur (jatah libur ikut diperbarui)">
              Libur…
            </button>
          )}
        </div>
        <div style={hint}>{KINDS.find(k => k.key === kind)?.hint}</div>

        <label style={label}>Shift {kind === 'shift' && <span style={{ color: '#c62828' }}>*</span>}</label>
        <select value={shiftId} onChange={e => pickShift(e.target.value)} style={{ width: '100%' }}>
          <option value="">{day.shift_id ? '— Pilih shift —' : 'Tanpa shift (tidak dijadwalkan)'}</option>
          {shifts.map(s => <option key={s.id} value={s.id}>{shiftLabel(s)}</option>)}
        </select>
        {!shiftId && withTimes && (
          <div style={{ ...warn, marginTop: '0.4rem' }}>
            Belum ada shift di jadwal hari ini — tanpa shift, hari ini <strong>tidak dinilai terlambat / pulang awal</strong>.
            Pilih shiftnya bila karyawan seharusnya dijadwalkan.
          </div>
        )}
        {shiftChanged && shiftId && (
          <div style={hint}>Jadwal (Rencana Tenaga Kerja) hari ini ikut diubah ke shift ini.</div>
        )}
        {shifts.length === 0 && <div style={hint}>Cabang karyawan belum memiliki shift aktif.</div>}

        {withTimes && (
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '0.6rem' }}>
            <div>
              <label style={label}>{kind === 'late' ? 'Jam Datang' : 'Jam Masuk'} <span style={{ color: '#c62828' }}>*</span></label>
              <input type="time" value={checkIn} onChange={e => { setCheckIn(e.target.value); setTimesTouched(true); }} style={{ width: '100%' }} />
            </div>
            <div>
              <label style={label}>Jam Pulang</label>
              <input type="time" value={checkOut} onChange={e => { setCheckOut(e.target.value); setTimesTouched(true); }} style={{ width: '100%' }} />
            </div>
          </div>
        )}
        {withTimes && lateHint && <div style={{ ...hint, color: lateHint.warn ? '#a06800' : '#888' }}>{lateHint.text}</div>}
        {withTimes && !checkOut && <div style={hint}>Jam pulang kosong: diambil dari absen perangkat bila ada, jika tidak tercatat tidak absen pulang.</div>}

        {backdated && (
          <div style={{ ...warn, marginTop: '0.6rem' }}>
            Tanggal sudah lewat: dicatat <strong>MUNDUR TANGGAL</strong>. Slip gaji yang sudah dibuat untuk periode ini perlu dibuat ulang.
          </div>
        )}

        <label style={label}>Alasan <span style={{ color: '#c62828' }}>*</span></label>
        <textarea value={reason} onChange={e => setReason(e.target.value)} rows={3} style={{ width: '100%' }}
          placeholder="Mis. hadir tetapi mesin absen mati, sudah dikonfirmasi manajer…" />

        <div style={{ ...(applyDirectly ? info : warn), marginTop: '0.6rem' }}>
          {applyDirectly
            ? 'Superuser: perubahan langsung diterapkan.'
            : 'Perubahan diajukan ke Persetujuan dan baru diterapkan setelah disetujui manajer.'}
        </div>
        {err && <div style={{ color: '#c62828', fontSize: '0.82rem', marginTop: '0.5rem' }}>{err}</div>}

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '0.5rem', marginTop: '1rem' }}>
          <button className="btn btn-secondary" onClick={onClose} disabled={saving}>Batal</button>
          <button className="btn btn-primary" onClick={submit} disabled={saving}>
            {saving ? 'Menyimpan…' : applyDirectly ? 'Terapkan' : 'Ajukan Persetujuan'}
          </button>
        </div>
      </div>
    </div>
  );
}

// ── the history dialog ──────────────────────────────────────────────────────

export default function AttendanceStatusDialog({ employee, onClose, onChanged }) {
  const [to, setTo] = useState('');           // '' = today
  const [data, setData] = useState(null);
  const [error, setError] = useState('');
  const [msg, setMsg] = useState('');
  const [editDay, setEditDay] = useState(null);
  const [leaveDay, setLeaveDay] = useState(null);
  const [busyId, setBusyId] = useState('');

  const load = useCallback(() => {
    getAttendanceStatusHistory(employee.id, to ? { to } : undefined)
      .then(r => { setData(r.data); setError(''); })
      .catch(e => setError(e?.response?.data?.error || 'Gagal memuat riwayat kehadiran.'));
  }, [employee.id, to]);
  useEffect(() => { load(); }, [load]);

  const changed = (text) => { setMsg(text); load(); onChanged?.(); };

  const cancelPending = async (p) => {
    setBusyId(p.id); setMsg('');
    try {
      await cancelAttendanceStatusRequest(p.id, '');
      changed('Pengajuan perubahan status dibatalkan.');
    } catch (e) {
      setError(e?.response?.data?.error || 'Gagal membatalkan pengajuan.');
    } finally {
      setBusyId('');
    }
  };

  const s = data?.summary;
  const today = data?.today || todayWIB();
  const atToday = !data || data.to >= today;

  return (
    <div style={overlay} onClick={onClose}>
      <div className="card" style={{ maxWidth: 980, width: '100%', maxHeight: '92vh', overflowY: 'auto', padding: '1rem 1.25rem' }}
        onClick={e => e.stopPropagation()}>
        <div style={{ display: 'flex', alignItems: 'center', gap: '0.75rem', marginBottom: '0.5rem' }}>
          <PersonAvatar name={employee.full_name} facePhotoPath={employee.face_photo_path} size={40} />
          <div style={{ flex: 1, minWidth: 0 }}>
            <h3 style={{ margin: 0 }}>Riwayat Kehadiran — {employee.full_name}</h3>
            <div style={{ fontSize: '0.78rem', color: '#889', fontFamily: 'monospace' }}>{employee.employee_code}</div>
          </div>
          <button className="btn btn-secondary btn-sm" onClick={onClose} aria-label="Tutup">✕</button>
        </div>

        <p style={{ fontSize: '0.82rem', color: '#667', margin: '0 0 0.75rem' }}>
          Ubah status hari yang tidak punya data absen (Alpa, tidak tercatat, lupa absen) — termasuk mengatur shift yang
          belum dijadwalkan. Untuk hari yang <em>ada datanya tetapi bermasalah</em> (setengah hari, ganti shift, batalkan libur),
          gunakan <strong>Koreksi Kehadiran</strong>.{' '}
          {data && (data.apply_directly
            ? <strong style={{ color: '#2e7d32' }}>Superuser: perubahan langsung diterapkan.</strong>
            : <strong style={{ color: '#a06800' }}>Perubahan menunggu persetujuan manajer.</strong>)}
        </p>

        {msg && <div style={{ background: '#e8f5e9', color: '#1b5e20', padding: '0.5rem 0.75rem', borderRadius: 6, fontSize: '0.85rem', marginBottom: '0.6rem' }}>{msg}</div>}
        {error && <div style={{ background: '#fdecea', color: '#b71c1c', padding: '0.5rem 0.75rem', borderRadius: 6, fontSize: '0.85rem', marginBottom: '0.6rem' }}>{error}</div>}

        <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', flexWrap: 'wrap', marginBottom: '0.6rem' }}>
          <button className="btn btn-secondary btn-sm" disabled={!data} onClick={() => setTo(shiftDays(data.from, -1))}>‹ 30 hari sebelumnya</button>
          <span style={{ fontSize: '0.85rem', color: '#445', fontWeight: 600 }}>
            {data ? `${fmtDay(data.from)} – ${fmtDay(data.to)}` : '…'}
          </span>
          <button className="btn btn-secondary btn-sm" disabled={atToday}
            onClick={() => { const n = shiftDays(data.to, 30); setTo(n >= today ? '' : n); }}>berikutnya ›</button>
          {!atToday && <button className="btn btn-secondary btn-sm" onClick={() => setTo('')}>Hari Ini</button>}
        </div>

        {s && (
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.4rem', marginBottom: '0.75rem', fontSize: '0.8rem' }}>
            <Stat label="Hadir" value={s.present} color="#2e7d32" />
            <Stat label="Terlambat" value={s.late} color={s.late ? '#a06800' : undefined} />
            <Stat label="Alpha" value={s.alpha} color={s.alpha ? '#c62828' : undefined} sub={s.alpha_unpaid ? `${s.alpha_unpaid} tidak dibayar` : null} />
            <Stat label="Libur" value={s.leave} color="#1565c0" />
            {s.closed > 0 && <Stat label="Cabang Tutup" value={s.closed} color="#8e2a1f" />}
            <Stat label="Tidak Absen Pulang" value={s.missing_checkout} color={s.missing_checkout ? '#a06800' : undefined} />
          </div>
        )}

        {!data && !error && <p style={{ color: '#888', textAlign: 'center', padding: '1.5rem' }}>Memuat…</p>}
        {data && (
          <div style={{ overflowX: 'auto' }}>
            <table style={{ width: '100%', fontSize: '0.85rem' }}>
              <thead>
                <tr><th>Tanggal</th><th>Shift</th><th>Masuk</th><th>Pulang</th><th>Status</th><th>Keterangan</th><th style={{ textAlign: 'right' }}>Aksi</th></tr>
              </thead>
              <tbody>
                {data.days.map(d => {
                  const notes = historyNotes(d);
                  const p = d.pending_request;
                  const problem = d.status === 'absent' || !d.status;
                  return (
                    <tr key={d.date} style={{ background: p ? '#fffbe9' : d.status === 'absent' ? '#fff7f7' : undefined }}>
                      <td style={{ whiteSpace: 'nowrap' }}>{fmtDay(d.date)}</td>
                      <td style={{ fontSize: '0.8rem', color: '#556' }}>{d.shift || <span style={{ color: '#bbb' }}>—</span>}</td>
                      <td style={{ whiteSpace: 'nowrap' }}>{d.check_in ? <>{fmtTime(d.check_in)} <SourceBadge source={d.check_in_source} /></> : <span style={{ color: '#ccc' }}>—</span>}</td>
                      <td style={{ whiteSpace: 'nowrap' }}>{d.check_out ? <>{fmtTime(d.check_out)} <SourceBadge source={d.check_out_source} /></> : <span style={{ color: '#ccc' }}>—</span>}</td>
                      <td>
                        {d.status ? <StatusChip status={d.status} /> : <span style={{ color: '#aab', fontSize: '0.8rem' }}>Tidak ada catatan</span>}
                        {p && <PendingNote p={p} />}
                      </td>
                      <td style={{ fontSize: '0.8rem' }}>
                        {notes.length === 0 ? <span style={{ color: '#ccc' }}>—</span> : notes.map((n, i) => (
                          <span key={i} style={{ color: n.warn ? '#b3261e' : '#556' }}>{i > 0 && ' · '}{n.text}</span>
                        ))}
                      </td>
                      <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>
                        {p ? (
                          <button className="btn btn-sm btn-secondary" disabled={busyId === p.id} onClick={() => cancelPending(p)}>
                            Batalkan Pengajuan
                          </button>
                        ) : d.editable ? (
                          <button className={`btn btn-sm ${problem ? 'btn-primary' : 'btn-secondary'}`} onClick={() => { setMsg(''); setEditDay(d); }}>
                            Ubah
                          </button>
                        ) : (
                          <span style={{ fontSize: '0.74rem', color: '#99a' }} title={d.locked_reason}>{d.locked_reason}</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {editDay && (
        <ChangeStatusForm employee={employee} day={editDay} shifts={data?.shifts || []} applyDirectly={!!data?.apply_directly}
          onClose={() => setEditDay(null)}
          onPickLeave={() => { setLeaveDay(editDay); setEditDay(null); }}
          onSaved={(applied) => {
            setEditDay(null);
            changed(applied
              ? 'Status kehadiran diubah dan langsung diterapkan.'
              : 'Perubahan status diajukan — menunggu persetujuan manajer di Persetujuan.');
          }} />
      )}
      {leaveDay && (
        <ToLeaveDialog record={{ id: leaveDay.record_id, full_name: employee.full_name, date: leaveDay.date }}
          onClose={() => setLeaveDay(null)}
          onSaved={(approved) => {
            setLeaveDay(null);
            changed(approved
              ? 'Hari diubah menjadi libur — jatah libur, evaluasi dan Rencana Tenaga Kerja diperbarui.'
              : 'Pengajuan libur dibuat dan menunggu persetujuan manajer; hari tetap Alpa sampai disetujui.');
          }} />
      )}
    </div>
  );
}

function Stat({ label, value, sub, color }) {
  return (
    <span style={{ background: '#f6f8fb', borderRadius: 6, padding: '0.3rem 0.6rem' }}>
      <span style={{ color: '#667' }}>{label}</span>{' '}
      <strong style={{ color: color || '#223' }}>{value}</strong>
      {sub && <span style={{ color: '#889' }}> · {sub}</span>}
    </span>
  );
}

const overlay = {
  position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.4)',
  display: 'flex', alignItems: 'center', justifyContent: 'center', padding: '1rem', zIndex: 100,
};
const label = { display: 'block', fontSize: '0.8rem', fontWeight: 600, color: '#444', margin: '0.75rem 0 0.25rem' };
const hint = { fontSize: '0.75rem', color: '#888', marginTop: '0.35rem' };
const warn = { fontSize: '0.78rem', background: '#fff8e1', color: '#8a5a00', padding: '0.45rem 0.6rem', borderRadius: 6 };
const info = { fontSize: '0.78rem', background: '#e8f5e9', color: '#1b5e20', padding: '0.45rem 0.6rem', borderRadius: 6 };

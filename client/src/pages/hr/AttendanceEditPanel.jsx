import { useCallback, useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import {
  getAttendanceStatusHistory, createAttendanceStatusRequest, cancelAttendanceStatusRequest,
  releaseAttendanceLeave, setAttendanceHalfDay, clearAttendanceHalfDay,
  setAttendanceServedShift, clearAttendanceServedShift,
} from '../../api';
import { todayWIB, wibHHMM, wibRFC3339 } from '../../time';
import { isBranchOperator } from '../../roles';
import PersonAvatar from '../../components/PersonAvatar';
import ToLeaveDialog from './ToLeaveDialog';
import { ManualViolationModal } from './PerformanceDashboard';

// Ubah Kehadiran — the side panel of Manajemen Absensi. One question, "what
// really happened that day?", whatever the day holds now. The server keeps
// one endpoint per correction (leave release, half day, ganti shift, status
// request), each refusing days that carry another correction, so saving runs
// them in order: first undo what is in the way (release the leave, clear a
// half day / ganti shift), then apply the chosen outcome.

const KINDS = [
  { key: 'present',  label: 'Hadir',             hint: 'Datang & pulang, jam diisi manual' },
  { key: 'late',     label: 'Terlambat',         hint: 'Isi jam datang sebenarnya' },
  { key: 'half',     label: 'Setengah Hari',     hint: 'Datang siang / pulang awal, gaji dipotong' },
  { key: 'no_punch', label: 'Hadir Tanpa Absen', hint: 'Hadir, lupa absen masuk & pulang' },
  { key: 'served',   label: 'Ganti Shift',       hint: 'Jalani shift lain, disetujui, tanpa sanksi' },
  { key: 'absent',   label: 'Alpa',              hint: 'Tidak hadir tanpa keterangan' },
  { key: 'leave',    label: 'Libur',             hint: 'Libur / tukar libur, memakai jatah' },
];
const KIND_LABEL = Object.fromEntries(KINDS.map(k => [k.key, k.label]));
const TIMED = ['present', 'late', 'half', 'served'];

// The day's outcome in the panel's vocabulary.
function outcomeOf(d) {
  if (!d || !d.status) return 'none';
  if (d.status !== 'present') return d.status; // absent | leave | closed
  if (d.served_shift) return 'served';
  if (d.is_half_day) return 'half';
  if (d.is_no_punch) return 'no_punch';
  if (d.is_late) return 'late';
  return 'present';
}

const OUTCOME_LABEL = { ...KIND_LABEL, none: 'Tidak ada catatan', holiday: 'Libur Nasional', closed: 'Cabang Tutup' };
const STRIP = {
  present: ['H', '#e7f4ea', '#1b5e20'], late: ['T', '#fff4e5', '#8a4b0f'], half: ['½', '#fff4e5', '#8a4b0f'],
  no_punch: ['H', '#ede7f6', '#4527a0'], served: ['H', '#e7f4ea', '#1b5e20'], absent: ['A', '#fdecea', '#b71c1c'],
  leave: ['L', '#e3f2fd', '#0d47a1'], holiday: ['N', '#f3e5f5', '#6a1b9a'], closed: ['X', '#fdf1f0', '#8e2a1f'], none: ['–', '#f1f3f5', '#646b7a'],
};

const addDays = (iso, n) => {
  const d = new Date(`${iso}T00:00:00Z`);
  d.setUTCDate(d.getUTCDate() + n);
  return d.toISOString().slice(0, 10);
};
const toMin = (hhmm) => { const [h, m] = hhmm.split(':').map(Number); return h * 60 + m; };
const fromMin = (m) => `${String(Math.floor(m / 60) % 24).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`;
const fmtLong = (iso) => new Date(`${iso}T00:00:00`).toLocaleDateString('id-ID', { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });
const errText = (e, fallback) => e?.response?.data?.error || fallback;

function draftFor(day, kind, shifts) {
  const shift = shifts.find(s => s.id === day.shift_id);
  const start = day.shift_start || shift?.start1 || '08:00';
  const end = day.shift_end || (shift ? (shift.end2 || shift.end1) : '16:00');
  const inT = day.check_in ? wibHHMM(day.check_in, '') : '';
  const outT = day.check_out ? wibHHMM(day.check_out, '') : '';
  return {
    kind,
    shiftId: day.shift_id || '',
    servedId: shifts.find(s => s.id !== day.shift_id)?.id || '',
    half: 'early',
    checkIn: inT || (kind === 'late' ? fromMin(toMin(start) + 30) : start),
    checkOut: outT || (kind === 'half' ? fromMin(toMin(start) + 300) : end),
    reason: '',
  };
}

// Which kind the form opens on: the day's own outcome, except that a day
// someone opens to fix (Alpa, Libur, nothing recorded) is usually a Hadir.
const initialKind = (o) => (['absent', 'leave', 'none', 'holiday', 'closed'].includes(o) ? 'present' : o);

// The parent keys this panel by employee + date, so moving to another day
// starts from a fresh state.
export default function AttendanceEditPanel({ employee, date, onDateChange, onClose, onChanged }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState('');
  const [msg, setMsg] = useState('');
  const [edited, setDraft] = useState(null); // null = the day's own values
  const [saving, setSaving] = useState(false);
  const [leaveRec, setLeaveRec] = useState(null);
  const [penalty, setPenalty] = useState(false);
  const operator = isBranchOperator();
  const today = todayWIB();

  const load = useCallback(() => {
    return getAttendanceStatusHistory(employee.id, { to: date })
      .then(r => { setData(r.data); setError(''); return r.data; })
      .catch(e => { setError(errText(e, 'Gagal memuat kehadiran karyawan.')); return null; });
  }, [employee.id, date]);

  useEffect(() => { load(); }, [load]);

  const day = useMemo(() => {
    if (!data) return null;
    return data.days.find(d => d.date === date) || { date, status: null };
  }, [data, date]);
  const shifts = useMemo(() => data?.shifts || [], [data]);
  const current = outcomeOf(day);

  const draft = edited ?? (day ? draftFor(day, initialKind(current), shifts) : null);

  const set = (patch) => setDraft({ ...draft, ...patch });
  const pickKind = (kind) => {
    const fresh = draftFor(day, kind, shifts);
    setDraft({ ...fresh, reason: draft.reason, shiftId: draft.shiftId, servedId: draft.servedId || fresh.servedId });
    setError('');
  };

  const applyDirectly = !!data?.apply_directly;
  const pending = day?.pending_request || null;
  const joined = data?.employee?.join_date?.slice?.(0, 10);
  const locked = (joined && date < joined) ? 'Sebelum tanggal bergabung'
    : day?.locked_reason === 'Karyawan sudah keluar' ? day.locked_reason : '';
  const strip = (data?.days || []).slice(-14);
  const noPunch = day && !day.check_in && !day.check_out;

  // ── saving: undo what blocks the new outcome, then apply it ──────────────
  const save = async () => {
    const d = draft;
    const note = d.reason.trim();
    if (!note) { setError('Isi alasan perubahan dulu — tercatat di riwayat dan dibaca oleh pemberi persetujuan.'); return; }
    if (TIMED.includes(d.kind) && d.kind !== 'served' && !d.checkIn) { setError('Jam masuk wajib diisi.'); return; }
    if (d.kind === 'served' && !d.servedId) { setError('Pilih shift yang dijalani.'); return; }
    if (d.kind === 'leave' && current === 'leave') { setError('Hari ini sudah libur.'); return; }
    setSaving(true); setError(''); setMsg('');

    let rec = day.record_id;
    let cur = current;
    const done = [];
    const statusRequest = async (kind, extra = {}) => {
      const payload = { employee_id: employee.id, date, kind, reason: note, ...extra };
      if (d.shiftId && d.shiftId !== (day.shift_id || '')) payload.shift_id = d.shiftId;
      const r = await createAttendanceStatusRequest(payload);
      return !!r.data?.applied;
    };
    // After an applied change the day may have gained a record.
    const refresh = async () => {
      const fresh = await load();
      const fd = fresh?.days.find(x => x.date === date);
      rec = fd?.record_id || rec;
      cur = outcomeOf(fd);
    };

    try {
      // 1. Clear what the server would refuse to change over.
      if (cur === 'leave' && d.kind !== 'leave') {
        if (!rec) throw new Error('Hari libur ini belum punya catatan kehadiran — jalankan Rekonsiliasi dulu.');
        const r = await releaseAttendanceLeave(rec, { note });
        done.push('libur hari ini dibatalkan');
        cur = r.data?.day_status === 'absent' ? 'absent' : 'present';
        await refresh();
      }
      if (cur === 'half' && d.kind !== 'half') { await clearAttendanceHalfDay(rec); done.push('setengah hari dibatalkan'); await refresh(); }
      if (cur === 'served' && d.kind !== 'served') { await clearAttendanceServedShift(rec); done.push('ganti shift dibatalkan'); await refresh(); }

      // 2. Apply the outcome.
      let waits = false;
      if (['present', 'late', 'no_punch', 'absent'].includes(d.kind)) {
        const sameTimes = (day.check_in ? wibHHMM(day.check_in, '') : '') === d.checkIn
          && (day.check_out ? wibHHMM(day.check_out, '') : '') === d.checkOut;
        // Same outcome and times, only the shift changed: a shift-only change.
        const kind = (d.kind === cur && (d.kind === 'no_punch' || d.kind === 'absent' || sameTimes)) ? 'shift' : d.kind;
        if (kind === 'shift' && !(d.shiftId && d.shiftId !== (day.shift_id || ''))) {
          if (!done.length) throw new Error('Belum ada perubahan — pilih hasil lain, atau ubah jam / shift.');
        } else {
          const times = (kind === 'present' || kind === 'late') ? { check_in: d.checkIn, check_out: d.checkOut || '' } : {};
          waits = !(await statusRequest(kind, times));
          done.push(waits ? `${KIND_LABEL[d.kind]} diajukan ke Persetujuan` : `ditandai ${KIND_LABEL[d.kind]}`);
        }
      } else if (d.kind === 'half' || d.kind === 'served') {
        // Both need a record that is present (half) or present / absent (served).
        const needPresent = d.kind === 'half' ? cur !== 'present' && cur !== 'late' : cur === 'none';
        if (needPresent) {
          if (!applyDirectly) throw new Error(`Tandai Hadir dulu (perlu persetujuan), lalu ${KIND_LABEL[d.kind]}.`);
          await statusRequest('present', { check_in: d.checkIn, check_out: d.checkOut || '' });
          done.push('ditandai Hadir');
          await refresh();
        }
        if (d.kind === 'half') {
          const payload = { type: d.half, note };
          if (d.half === 'late') payload.start_time = wibRFC3339(date, d.checkIn);
          else payload.end_time = wibRFC3339(date, d.checkOut);
          await setAttendanceHalfDay(rec, payload);
          done.push(`setengah hari (${d.half === 'late' ? 'datang siang' : 'pulang awal'})`);
        } else {
          await setAttendanceServedShift(rec, { shift_id: d.servedId, note });
          done.push('ganti shift');
        }
      } else if (d.kind === 'leave') {
        if (cur !== 'absent' || !noPunch) {
          if (!applyDirectly || cur === 'none') throw new Error('Libur hanya untuk hari Alpa tanpa absen. Tandai Alpa dulu.');
          await statusRequest('absent');
          done.push('ditandai Alpa');
          await refresh();
        }
        // The leave type, allowance and approval are chosen in the leave dialog.
        setLeaveRec({ id: rec, full_name: employee.full_name, date });
        setSaving(false);
        if (done.length) onChanged?.();
        return;
      }

      setMsg(cap(done.join(', ')) + '.' + (waits ? ' Status hari ini tetap sampai disetujui manajer.' : ''));
      setDraft(null);
      await load();
      onChanged?.();
    } catch (e) {
      setError((done.length ? `Sebagian tersimpan (${done.join(', ')}). ` : '') + (e.message && !e.response ? e.message : errText(e, 'Gagal menyimpan perubahan.')));
      if (done.length) { setDraft(null); load(); onChanged?.(); }
    } finally {
      setSaving(false);
    }
  };

  const cancelPending = async () => {
    setSaving(true); setError('');
    try {
      await cancelAttendanceStatusRequest(pending.id, '');
      setMsg('Pengajuan dibatalkan.');
      setDraft(null);
      await load();
      onChanged?.();
    } catch (e) {
      setError(errText(e, 'Gagal membatalkan pengajuan.'));
    } finally {
      setSaving(false);
    }
  };

  const servedChoices = shifts.filter(s => s.id !== (day?.shift_id || ''));

  return (
    <aside aria-label="Ubah Kehadiran" className="card" style={{ flex: '1 1 380px', maxWidth: 460, padding: '1.1rem', display: 'flex', flexDirection: 'column', gap: '0.9rem', alignSelf: 'flex-start' }}>
      <div style={{ display: 'flex', gap: '0.75rem', alignItems: 'flex-start' }}>
        <PersonAvatar name={employee.full_name} facePhotoPath={employee.face_photo_path} photoPath={employee.photo_path} size={56} />
        <div style={{ flex: 1, minWidth: 0 }}>
          <div style={{ fontSize: '0.7rem', color: 'var(--ink-3)', fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.04em' }}>Ubah Kehadiran</div>
          <h2 style={{ margin: '0.1rem 0 0', fontSize: '1.1rem' }}>{employee.full_name}</h2>
          <div style={{ fontSize: '0.78rem', color: 'var(--ink-2)' }}>
            {employee.employee_code}{employee.position_name ? ` · ${employee.position_name}` : ''} · {employee.branch_name}{employee.division_name ? ` / ${employee.division_name}` : ''}
          </div>
        </div>
        <button type="button" className="btn btn-secondary btn-sm" onClick={onClose} aria-label="Tutup panel">✕</button>
      </div>

      <div style={{ display: 'flex', alignItems: 'center', gap: '0.4rem', background: 'var(--surface-2)', borderRadius: 8, padding: '0.5rem 0.6rem' }}>
        <button type="button" className="btn btn-secondary btn-sm" aria-label="Hari sebelumnya" onClick={() => onDateChange(addDays(date, -1))}>‹</button>
        <div style={{ flex: 1, textAlign: 'center', minWidth: 0 }}>
          <input type="date" value={date} max={today} aria-label="Tanggal"
            onChange={e => e.target.value && onDateChange(e.target.value > today ? today : e.target.value)}
            style={{ fontWeight: 700, fontSize: '0.9rem' }} />
          <div style={{ fontSize: '0.75rem', color: 'var(--ink-2)', marginTop: '0.15rem' }}>
            {fmtLong(date)} · Saat ini: <strong>{day ? OUTCOME_LABEL[current] : '…'}</strong>
            {day?.check_in ? ` · ${wibHHMM(day.check_in, '')}–${day.check_out ? wibHHMM(day.check_out, '') : '?'}` : ''}
            {day?.shift ? ` · ${day.shift}` : day ? ' · tanpa shift' : ''}
            {day?.leave_type ? ` · ${day.leave_type}` : ''}
          </div>
        </div>
        <button type="button" className="btn btn-secondary btn-sm" aria-label="Hari berikutnya" disabled={date >= today} onClick={() => onDateChange(addDays(date, 1))}>›</button>
      </div>

      {strip.length > 0 && (
        <div>
          <div style={sectionLabel}>14 hari terakhir</div>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(14, minmax(0, 1fr))', gap: 3 }}>
            {strip.map(sd => {
              const o = outcomeOf(sd);
              const [code, bg, fg] = STRIP[o] || STRIP.none;
              const on = sd.date === date;
              return (
                <button key={sd.date} type="button" onClick={() => onDateChange(sd.date)}
                  title={`${fmtLong(sd.date)}: ${OUTCOME_LABEL[o]}`} aria-pressed={on}
                  style={{ height: 34, padding: 0, border: on ? '2px solid var(--accent)' : '1px solid transparent', borderRadius: 4, background: bg, color: fg, fontSize: '0.62rem', fontWeight: 700, display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', cursor: 'pointer' }}>
                  <span>{Number(sd.date.slice(8))}</span><span>{code}</span>
                </button>
              );
            })}
          </div>
          <div style={{ fontSize: '0.7rem', color: 'var(--ink-3)', marginTop: '0.25rem' }}>H Hadir · T Terlambat · ½ Setengah hari · A Alpa · L Libur · X Cabang tutup — klik hari untuk mengubahnya</div>
        </div>
      )}

      {msg && <div role="status" style={okBox}>{msg}</div>}
      {error && <div role="alert" style={errBox}>{error}</div>}
      {!data && !error && <div style={{ color: 'var(--ink-3)', textAlign: 'center', padding: '1rem' }}>Memuat…</div>}

      {data && locked && <div style={warnBox}>{locked} — hari ini tidak dapat diubah.</div>}

      {data && !locked && pending && (
        <div style={warnBox}>
          Menunggu persetujuan: <strong>{pending.kind_label || KIND_LABEL[pending.kind] || pending.kind}</strong>
          {pending.reason ? <> — “{pending.reason}”</> : null}
          <div style={{ marginTop: '0.4rem' }}>
            <button type="button" className="btn btn-secondary btn-sm" disabled={saving} onClick={cancelPending}>Batalkan Pengajuan</button>
          </div>
        </div>
      )}

      {data && !locked && !pending && draft && (
        <>
          <fieldset style={{ border: 'none', padding: 0, margin: 0 }}>
            <legend style={{ fontSize: '0.85rem', fontWeight: 700, marginBottom: '0.45rem', padding: 0 }}>Apa yang sebenarnya terjadi hari itu?</legend>
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: '0.4rem' }}>
              {KINDS.map(k => {
                const on = draft.kind === k.key;
                return (
                  <button key={k.key} type="button" aria-pressed={on} onClick={() => pickKind(k.key)}
                    style={{ textAlign: 'left', padding: '0.45rem 0.6rem', borderRadius: 8, cursor: 'pointer', border: `2px solid ${on ? 'var(--accent)' : 'var(--line)'}`, background: on ? 'var(--accent-soft)' : 'var(--surface)', color: 'var(--ink)' }}>
                    <div style={{ fontSize: '0.83rem', fontWeight: 700 }}>{k.label}{k.key === current ? <span style={{ fontWeight: 400, color: 'var(--ink-3)' }}> · saat ini</span> : null}</div>
                    <div style={{ fontSize: '0.7rem', color: 'var(--ink-2)', marginTop: 2 }}>{k.hint}</div>
                  </button>
                );
              })}
            </div>
          </fieldset>

          <label style={fieldLabel}>Shift terjadwal hari ini
            <select value={draft.shiftId} onChange={e => set({ shiftId: e.target.value })}>
              <option value="">{day.shift_id ? '— Pilih shift —' : 'Tanpa shift (tidak dinilai terlambat)'}</option>
              {shifts.map(s => <option key={s.id} value={s.id}>{s.name} ({s.code}) · {s.start1}–{s.end2 || s.end1}</option>)}
            </select>
          </label>

          {draft.kind === 'served' && (
            <label style={fieldLabel}>Shift yang dijalani
              <select value={draft.servedId} onChange={e => set({ servedId: e.target.value })}>
                <option value="">{servedChoices.length ? '— Pilih shift —' : 'Tidak ada shift lain di cabang ini'}</option>
                {servedChoices.map(s => <option key={s.id} value={s.id}>{s.name} ({s.code}) · {s.start1}–{s.end2 || s.end1}</option>)}
              </select>
            </label>
          )}

          {draft.kind === 'half' && (
            <div style={{ display: 'flex', gap: '0.4rem' }}>
              {[['late', 'Datang Siang'], ['early', 'Pulang Awal']].map(([k, l]) => (
                <button key={k} type="button" aria-pressed={draft.half === k} onClick={() => set({ half: k })}
                  className={`btn btn-sm ${draft.half === k ? 'btn-primary' : 'btn-secondary'}`} style={{ flex: 1 }}>{l}</button>
              ))}
            </div>
          )}

          {TIMED.includes(draft.kind) && draft.kind !== 'served' && (
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '0.6rem' }}>
              <label style={fieldLabel}>{draft.kind === 'half' && draft.half === 'late' ? 'Jam mulai kerja' : draft.kind === 'late' ? 'Jam datang' : 'Jam masuk'}
                <input type="time" value={draft.checkIn} onChange={e => set({ checkIn: e.target.value })} />
              </label>
              <label style={fieldLabel}>Jam pulang
                <input type="time" value={draft.checkOut} onChange={e => set({ checkOut: e.target.value })} />
              </label>
            </div>
          )}

          {draft.kind === 'leave' && (
            <div style={hint}>Jenis libur dan jatahnya dipilih di langkah berikutnya.</div>
          )}

          <label style={fieldLabel}>Alasan perubahan <span style={{ color: 'var(--alert-ink, #b71c1c)' }}>wajib</span>
            <textarea rows={2} value={draft.reason} onChange={e => set({ reason: e.target.value })}
              placeholder="Mis. diminta masuk oleh manajer (kesepakatan lisan)" />
          </label>

          <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap' }}>
            <button type="button" className="btn btn-primary" style={{ flex: '1 1 auto' }} disabled={saving} onClick={save}>
              {saving ? 'Menyimpan…' : draft.kind === 'leave' ? 'Lanjut ke Libur…' : applyDirectly ? 'Simpan perubahan' : 'Simpan / ajukan'}
            </button>
            <button type="button" className="btn btn-secondary" disabled={saving} onClick={() => { setDraft(null); setError(''); }}>Reset</button>
          </div>
          {!applyDirectly && <div style={hint}>Perubahan status hadir/alpa menunggu persetujuan manajer; libur, setengah hari dan ganti shift langsung tersimpan.</div>}
        </>
      )}

      <div style={{ display: 'flex', gap: '1rem', flexWrap: 'wrap', fontSize: '0.8rem', borderTop: '1px solid var(--line-soft)', paddingTop: '0.7rem' }}>
        {!operator && <button type="button" className="btn btn-secondary btn-sm" onClick={() => setPenalty(true)}>+ Catat pelanggaran</button>}
        {!operator && <Link to={`/hr/employees/${employee.id}`} style={{ alignSelf: 'center' }}>Buka profil karyawan</Link>}
      </div>

      {leaveRec && (
        <ToLeaveDialog record={leaveRec} onClose={() => setLeaveRec(null)}
          onSaved={(approved, overQuota) => {
            setLeaveRec(null);
            setMsg(approved
              ? (overQuota ? 'Diubah menjadi Tukar Libur MELEBIHI JATAH — kelebihannya dinilai saat evaluasi.' : 'Hari diubah menjadi libur — jatah libur dan evaluasi diperbarui.')
              : 'Pengajuan libur dibuat dan menunggu persetujuan manajer; hari tetap Alpa sampai disetujui.');
            setDraft(null);
            load();
            onChanged?.();
          }} />
      )}
      {penalty && (
        <ManualViolationModal
          presetEmployee={{ id: employee.id, label: `${employee.full_name} (${employee.employee_code})` }}
          presetDate={date}
          onClose={() => setPenalty(false)}
          onSaved={() => { setPenalty(false); setMsg('Pelanggaran dicatat.'); }} />
      )}
    </aside>
  );
}

const cap = (s) => s.charAt(0).toUpperCase() + s.slice(1);
const sectionLabel = { fontSize: '0.7rem', color: 'var(--ink-3)', fontWeight: 700, textTransform: 'uppercase', letterSpacing: '0.04em', marginBottom: '0.35rem' };
const fieldLabel = { display: 'flex', flexDirection: 'column', gap: '0.25rem', fontSize: '0.78rem', fontWeight: 600, color: 'var(--ink-2)' };
const hint = { fontSize: '0.75rem', color: 'var(--ink-3)' };
const okBox = { background: '#e7f4ea', color: '#1b5e20', padding: '0.5rem 0.7rem', borderRadius: 6, fontSize: '0.82rem' };
const errBox = { background: '#fdecea', color: '#b71c1c', padding: '0.5rem 0.7rem', borderRadius: 6, fontSize: '0.82rem' };
const warnBox = { background: '#fff8e1', color: '#6d4c00', padding: '0.55rem 0.7rem', borderRadius: 6, fontSize: '0.82rem' };

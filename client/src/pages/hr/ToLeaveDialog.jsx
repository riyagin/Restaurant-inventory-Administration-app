import { useEffect, useState } from 'react';
import { getLeaveTypes, getAttendanceLeaveInfo, markAttendanceAsLeave } from '../../api';
import { todayWIB } from '../../time';

// Alpa → Libur, shared by Koreksi Kehadiran and the attendance dashboard's
// Riwayat dialog. record: an attendance row ({ id, full_name, date }).

const todayStr = () => todayWIB();
const fmtDate = (iso) => new Date(iso + 'T00:00:00').toLocaleDateString('id-ID', { day: 'numeric', month: 'short', year: 'numeric' });
const hintStyle = { fontSize: '0.75rem', color: '#888', marginTop: '0.35rem' };
const warnStyle = { fontSize: '0.78rem', background: '#fff8e1', color: '#8a5a00', padding: '0.45rem 0.6rem', borderRadius: '6px' };
const overlayStyle = {
  position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.4)',
  display: 'flex', alignItems: 'center', justifyContent: 'center', padding: '1rem', zIndex: 110,
};
const labelStyle = { display: 'block', fontSize: '0.8rem', fontWeight: 600, color: '#444', margin: '0.75rem 0 0.25rem' };

// ── Alpa → Libur: an unrecorded day off, keyed in after the fact ────────────

export default function ToLeaveDialog({ record, onClose, onSaved }) {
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

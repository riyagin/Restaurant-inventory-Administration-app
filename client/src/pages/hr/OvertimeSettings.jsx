import { useEffect, useState } from 'react';
import { getPayrollSettings, savePayrollSettings } from '../../api';
import { canApprove, isAdminRole } from '../../roles';
import { fmtIDR } from '../../format';

// Pengaturan Lembur — the default overtime multiplier a new employee starts
// with (onboarding prefill, HR import). Each employee's own multiplier is
// edited on their Gaji tab and is what payroll uses. The example
// mirrors CalcLine (service/payroll.go): hourly = hours × hourly rate × multiplier,
// daily = days × daily rate × multiplier, rounded once on the line total.

const MIN = 1;
const MAX = 5;

const fmtX = (v) => `${Number(v).toLocaleString('id-ID', { maximumFractionDigits: 2 })}×`;

export default function OvertimeSettings() {
  const canEdit = isAdminRole() || canApprove();
  const [saved, setSaved] = useState(null);
  const [value, setValue] = useState('');
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  useEffect(() => {
    getPayrollSettings()
      .then(({ data }) => { setSaved(data.overtime_multiplier); setValue(String(data.overtime_multiplier)); })
      .catch(() => setError('Gagal memuat pengaturan lembur'))
      .finally(() => setLoading(false));
  }, []);

  const num = Number(String(value).replace(',', '.'));
  const valid = value !== '' && Number.isFinite(num) && num >= MIN && num <= MAX;
  const dirty = valid && saved !== null && Math.round(num * 100) !== Math.round(saved * 100);

  const handleSave = async (e) => {
    e.preventDefault();
    setError(''); setNotice('');
    if (!valid) { setError(`Pengali lembur harus antara ${MIN} dan ${MAX}`); return; }
    setSaving(true);
    try {
      const { data } = await savePayrollSettings({ overtime_multiplier: num });
      setSaved(data.overtime_multiplier);
      setValue(String(data.overtime_multiplier));
      setNotice('Pengali default disimpan. Berlaku untuk karyawan baru.');
    } catch (err) {
      setError(err.response?.data?.error || 'Gagal menyimpan pengaturan lembur');
    } finally {
      setSaving(false);
    }
  };

  // Worked example: Rp 100.000/day over an 8-hour branch day.
  const exDaily = 100000;
  const exHours = 8;
  const exHourly = Math.round(exDaily / exHours);
  const m = valid ? num : (saved ?? 1.5);

  return (
    <div style={{ maxWidth: 760 }}>
      <h1 style={{ marginBottom: 4 }}>Pengaturan Lembur</h1>
      <p style={{ color: '#667', marginTop: 0 }}>
        Pengali default untuk karyawan baru (onboarding dan impor). Setiap karyawan punya pengali lembur sendiri yang
        dipakai penggajian — ubah per karyawan di tab Gaji pada halaman karyawan. Mengubah default di sini tidak
        mengubah pengali karyawan yang sudah ada.
      </p>

      {loading ? (
        <div style={{ color: '#999' }}>Memuat…</div>
      ) : (
        <>
          <form className="card" onSubmit={handleSave} style={{ padding: '1.25rem 1.5rem' }}>
            {error && <div className="error-msg" style={{ marginBottom: '1rem' }}>{error}</div>}
            {notice && <div style={{ background: '#e6f4ea', color: '#1e7e34', padding: '0.6rem 0.8rem', borderRadius: 8, marginBottom: '1rem' }}>{notice}</div>}
            <div className="form-group" style={{ maxWidth: 260 }}>
              <label>Pengali Lembur Default</label>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <input
                  type="number" step="0.05" min={MIN} max={MAX}
                  value={value}
                  disabled={!canEdit}
                  onChange={e => { setValue(e.target.value); setNotice(''); }}
                />
                <span style={{ color: '#667' }}>×</span>
              </div>
              <div style={{ fontSize: '0.78rem', color: '#8a93a6', marginTop: 4 }}>Antara {MIN} dan {MAX}. Saat ini {saved !== null ? fmtX(saved) : '-'}.</div>
            </div>
            {canEdit ? (
              <button type="submit" className="btn btn-primary" disabled={saving || !dirty}>
                {saving ? 'Menyimpan…' : 'Simpan'}
              </button>
            ) : (
              <div style={{ fontSize: '0.85rem', color: '#667' }}>Hanya admin atau manajer yang dapat mengubah pengali lembur.</div>
            )}
          </form>

          <div className="card" style={{ padding: '1.25rem 1.5rem', marginTop: '1rem' }}>
            <h2 style={{ fontSize: '1rem', marginTop: 0 }}>Cara menghitung</h2>
            <table style={{ width: '100%', fontSize: '0.9rem' }}>
              <tbody>
                <tr><td style={{ padding: '4px 0', color: '#667', width: 190 }}>Tarif per jam</td><td>Tarif harian ÷ jam kerja standar cabang (jam masuk → jam pulang)</td></tr>
                <tr><td style={{ padding: '4px 0', color: '#667' }}>Lembur per jam</td><td>Jam lembur × tarif per jam × pengali</td></tr>
                <tr><td style={{ padding: '4px 0', color: '#667' }}>Lembur per hari</td><td>Hari lembur × tarif harian × pengali</td></tr>
              </tbody>
            </table>
            <div style={{ marginTop: '0.75rem', padding: '0.75rem 1rem', background: '#f6f7fa', borderRadius: 8, fontSize: '0.85rem' }}>
              <strong>Contoh</strong> — tarif harian {fmtIDR(exDaily)}, jam kerja {exHours} jam, pengali {fmtX(m)}:
              <div>Tarif per jam = {fmtIDR(exDaily)} ÷ {exHours} = {fmtIDR(exHourly)}</div>
              <div>3 jam lembur = 3 × {fmtIDR(exHourly)} × {fmtX(m)} = <strong>{fmtIDR(Math.round(3 * exHourly * m))}</strong></div>
              <div>1 hari lembur = {fmtIDR(exDaily)} × {fmtX(m)} = <strong>{fmtIDR(Math.round(exDaily * m))}</strong></div>
            </div>
            <p style={{ fontSize: '0.8rem', color: '#8a93a6', marginBottom: 0 }}>
              Jam lembur diambil dari pengajuan lembur yang disetujui dalam periode gaji; hari lembur diisi saat review.
              Perubahan pengali karyawan berlaku untuk baris gaji yang dibuat atau di-review setelah disimpan — regenerasi periode yang masih terbuka bila perlu.
            </p>
          </div>
        </>
      )}
    </div>
  );
}

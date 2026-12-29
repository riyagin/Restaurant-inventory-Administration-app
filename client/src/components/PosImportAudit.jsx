import { useEffect, useState } from 'react';
import { getPosImportAudit } from '../api';
import { fmtDateTime } from '../time';

// "File vs Input" — what the POS file said next to what was saved, for one
// uploaded file (which may span several import dates). Computed by the server
// from the parse it stored itself, so the "File" column cannot have been edited
// along with the figures it checks. See migration 098 / service/pos_import_audit.go.

const idr = (v) =>
  new Intl.NumberFormat('id-ID', { style: 'currency', currency: 'IDR', maximumFractionDigits: 0 }).format(v);
const signed = (v) => (v > 0 ? `+${idr(v)}` : idr(v));

const SECTIONS = [
  { key: 'cash',     title: 'Kas / Pembayaran' },
  { key: 'revenue',  title: 'Pendapatan per Kategori' },
  { key: 'discount', title: 'Diskon' },
  { key: 'expense',  title: 'Biaya Tambahan / Ongkir' },
];

const th = { fontSize: '0.75rem', fontWeight: 600, color: '#666', padding: '0.3rem 0.5rem', textAlign: 'right', whiteSpace: 'nowrap' };
const td = { fontSize: '0.82rem', padding: '0.3rem 0.5rem', textAlign: 'right', whiteSpace: 'nowrap' };

export function PosAuditBadge({ audit }) {
  if (!audit) return <span style={{ color: '#ccc', fontSize: '0.78rem' }} title="Import sebelum fitur audit">—</span>;
  const edited = audit.edited_count > 0;
  return (
    <span style={{ display: 'inline-flex', gap: '0.3rem', flexWrap: 'wrap' }}>
      <span style={{
        fontSize: '0.72rem', fontWeight: 600, padding: '0.1rem 0.45rem', borderRadius: '4px', whiteSpace: 'nowrap',
        background: edited ? '#fff3e0' : '#e8f5e9', color: edited ? '#b45309' : '#2e7d32',
      }}>
        {edited ? `${audit.edited_count} diubah` : 'Sesuai file'}
      </span>
      {audit.commission_count > 0 && (
        <span style={{ fontSize: '0.72rem', fontWeight: 600, padding: '0.1rem 0.45rem', borderRadius: '4px', background: '#f3e9fd', color: '#6c3483', whiteSpace: 'nowrap' }}>
          {audit.commission_count} komisi
        </span>
      )}
    </span>
  );
}

export default function PosImportAudit({ batchId }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState('');

  useEffect(() => {
    let live = true;
    getPosImportAudit(batchId)
      .then(r => live && setData(r.data))
      .catch(err => live && setError(err.response?.data?.error || 'Gagal memuat audit'));
    return () => { live = false; };
  }, [batchId]);

  if (error) return <div style={{ color: '#e74c3c', fontSize: '0.85rem' }}>{error}</div>;
  if (!data) return <div style={{ color: '#888', fontSize: '0.85rem' }}>Memuat audit…</div>;

  const hasCommission = data.commissions.length > 0;

  return (
    <div>
      <div style={{ display: 'flex', gap: '1.5rem', flexWrap: 'wrap', alignItems: 'baseline', marginBottom: '0.75rem' }}>
        <div style={{ fontSize: '0.78rem', fontWeight: 600, color: '#666', textTransform: 'uppercase' }}>Audit: File POS vs Input</div>
        <span style={{ fontSize: '0.8rem', color: '#888' }}>
          File dibaca {fmtDateTime(data.parsed_at)}{data.parsed_by_name && ` oleh ${data.parsed_by_name}`} ·
          dikonfirmasi {fmtDateTime(data.confirmed_at)}{data.confirmed_by_name && ` oleh ${data.confirmed_by_name}`}
        </span>
        <span style={{
          fontSize: '0.78rem', fontWeight: 600, padding: '0.15rem 0.55rem', borderRadius: '4px',
          background: data.edited_count ? '#fff3e0' : '#e8f5e9', color: data.edited_count ? '#b45309' : '#2e7d32',
        }}>
          {data.edited_count ? `${data.edited_count} angka diubah manual` : 'Semua angka sesuai file'}
        </span>
      </div>

      {data.imports.length > 1 && (
        <p style={{ fontSize: '0.8rem', color: '#888', margin: '0 0 0.6rem' }}>
          File ini mencakup {data.imports.length} tanggal; angka di bawah adalah total seluruh file.
        </p>
      )}
      {data.imports.length === 0 && (
        <p style={{ fontSize: '0.8rem', color: '#b45309', margin: '0 0 0.6rem' }}>
          Import dari file ini sudah dihapus. Angka yang tersimpan saat konfirmasi tetap ditampilkan.
        </p>
      )}
      {data.date_changed && (
        <p style={{ fontSize: '0.82rem', color: '#b45309', margin: '0 0 0.6rem', fontWeight: 500 }}>
          ⚠ Tanggal diubah: file {data.file_dates.join(', ')} → disimpan {data.saved_dates.join(', ')}
        </p>
      )}

      {hasCommission && (
        <div style={{ marginBottom: '1rem' }}>
          <div style={{ fontSize: '0.78rem', fontWeight: 600, color: '#6c3483', marginBottom: '0.3rem' }}>Komisi platform (input manual)</div>
          <table style={{ width: '100%', borderCollapse: 'collapse' }}>
            <thead>
              <tr style={{ borderBottom: '1px solid #eee' }}>
                <th style={{ ...th, textAlign: 'left' }}>Metode Bayar</th>
                <th style={th}>Di File POS</th>
                <th style={th}>Dasar Komisi</th>
                <th style={th}>Diterima (diinput)</th>
                <th style={th}>Komisi</th>
                <th style={th}>%</th>
              </tr>
            </thead>
            <tbody>
              {data.commissions.map((c, i) => (
                <tr key={i} style={{ borderBottom: '1px solid #f4f4f4' }}>
                  <td style={{ ...td, textAlign: 'left', fontWeight: 500 }}>{c.payment_label}</td>
                  <td style={td}>{idr(c.file_amount)}</td>
                  <td style={{ ...td, color: c.base_edited ? '#b45309' : undefined, fontWeight: c.base_edited ? 600 : undefined }}
                    title={c.base_edited ? 'Jumlah kas sudah diubah sebelum komisi diterapkan' : undefined}>
                    {idr(c.pos_amount)}{c.base_edited && ' ⚠'}
                  </td>
                  <td style={{ ...td, fontWeight: 600 }}>{idr(c.real_amount)}</td>
                  <td style={{ ...td, color: '#8e44ad', fontWeight: 600 }}>{c.commission ? idr(c.commission) : '—'}</td>
                  <td style={td}>{c.commission ? `${c.percent.toFixed(2)}%` : '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {SECTIONS.map(sec => {
        const rows = data.rows.filter(r => r.section === sec.key);
        if (rows.length === 0) return null;
        return (
          <div key={sec.key} style={{ marginBottom: '0.9rem' }}>
            <div style={{ fontSize: '0.78rem', fontWeight: 600, color: '#555', marginBottom: '0.3rem' }}>{sec.title}</div>
            <table style={{ width: '100%', borderCollapse: 'collapse' }}>
              <thead>
                <tr style={{ borderBottom: '1px solid #eee' }}>
                  <th style={{ ...th, textAlign: 'left' }}>Keterangan</th>
                  <th style={{ ...th, textAlign: 'left' }}>Akun</th>
                  <th style={th}>Di File POS</th>
                  {hasCommission && <th style={th}>Komisi</th>}
                  <th style={th}>Disimpan</th>
                  <th style={th}>Selisih Manual</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r, i) => (
                  <tr key={i} style={{ borderBottom: '1px solid #f4f4f4', background: r.edited ? '#fff8e1' : undefined }}>
                    <td style={{ ...td, textAlign: 'left', fontWeight: 500 }}>{r.label}</td>
                    <td style={{ ...td, textAlign: 'left', color: '#888', fontSize: '0.76rem' }}>{r.account_name || '—'}</td>
                    <td style={td}>{idr(r.file_amount)}</td>
                    {hasCommission && (
                      <td style={{ ...td, color: r.commission_cut ? '#8e44ad' : '#ccc' }}>
                        {r.commission_cut ? `-${idr(r.commission_cut)}` : '—'}
                      </td>
                    )}
                    <td style={{ ...td, fontWeight: 600 }}>{idr(r.saved)}</td>
                    <td style={{ ...td, fontWeight: 700, color: r.edited ? '#b45309' : '#ccc' }}>
                      {r.edited ? signed(r.diff) : '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        );
      })}
      <p style={{ fontSize: '0.75rem', color: '#999', margin: 0 }}>
        "Selisih Manual" = angka disimpan dikurangi angka file setelah komisi. Diskon dibandingkan sebagai total
        (pembagian per divisi dibulatkan). File Excel tidak disimpan — unduh ulang dari POS bila perlu.
      </p>
    </div>
  );
}

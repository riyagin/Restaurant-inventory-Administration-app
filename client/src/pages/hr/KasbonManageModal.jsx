import { useEffect, useState } from 'react';
import { getAccounts, manageKasbon, voidKasbon } from '../../api';
import CurrencyInput from '../../components/CurrencyInput';
import { fmtIDR } from '../../format';

// Manager / superuser: edit or cancel a kasbon that is pending, approved or
// already processed (disbursed). Server: PUT /hr/kasbons/:id/manage and
// POST /hr/kasbons/:id/void (service/kasbon_manage.go).
//
// For a processed kasbon the deducted installments are history: the schedule
// edited here covers only what is still owed (amount − repaid). A change of
// amount or fund source posts one correcting journal entry; cancelling returns
// what is still owed to the fund source.

const MAX_REPAYMENT_MONTHS = 12; // service.MaxRepaymentMonths

const firstOf = (d) => {
  const x = new Date(d);
  return `${x.getFullYear()}-${String(x.getMonth() + 1).padStart(2, '0')}-01`;
};
const addMonths = (iso, n) => {
  const d = new Date(iso);
  d.setDate(1);
  d.setMonth(d.getMonth() + n);
  return firstOf(d);
};
const monthLabel = (v) => (v ? new Date(v).toLocaleDateString('id-ID', { month: 'long', year: 'numeric' }) : '');
const isFundSource = (a) => a.account_type === 'asset' && !a.is_system;

export default function KasbonManageModal({ kasbon: k, mode, onClose, onSaved }) {
  const processed = k.status === 'processed';
  const installments = k.installments || [];
  const deducted = installments.filter((i) => i.status === 'deducted');
  const deductedSum = deducted.reduce((s, i) => s + Number(i.amount), 0);
  const deductedMonths = new Set(deducted.map((i) => firstOf(i.due_month)));

  // A disbursed kasbon is rescheduled from this month; an unpaid one from its request month.
  const startMonth = processed ? firstOf(new Date()) : firstOf(k.request_date);
  const monthChoices = Array.from({ length: MAX_REPAYMENT_MONTHS + 1 }, (_, i) => addMonths(startMonth, i))
    .filter((m) => !deductedMonths.has(m));

  const [accounts, setAccounts] = useState([]);
  const [form, setForm] = useState({
    amount: String(k.amount),
    details: k.details || '',
    sending_method: k.sending_method || '',
    fund_source_account_id: k.fund_source_account_id || '',
  });
  const [rows, setRows] = useState(() => {
    const pending = installments.filter((i) => i.status === 'pending')
      .map((i) => ({ due_month: firstOf(i.due_month), amount: String(i.amount) }));
    return pending.length > 0 ? pending : [{ due_month: monthChoices[0], amount: '' }];
  });
  const [reason, setReason] = useState('');
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    if (mode !== 'edit') return;
    getAccounts().then((r) => setAccounts((r.data || []).filter(isFundSource))).catch(() => setAccounts([]));
  }, [mode]);

  const amount = Math.round(Number(form.amount || 0));
  const owed = processed ? amount - deductedSum : amount;
  const rowsSum = rows.reduce((s, r) => s + Math.round(Number(r.amount || 0)), 0);
  const stillOwedNow = installments.filter((i) => i.status === 'pending').reduce((s, i) => s + Number(i.amount), 0);

  const setRow = (idx, patch) => setRows((rs) => rs.map((r, i) => (i === idx ? { ...r, ...patch } : r)));
  const addRow = () => setRows((rs) => {
    const used = new Set(rs.map((r) => r.due_month));
    const next = monthChoices.find((m) => !used.has(m));
    return next && rs.length < MAX_REPAYMENT_MONTHS ? [...rs, { due_month: next, amount: '' }] : rs;
  });
  const splitEvenly = () => setRows((rs) => {
    const n = rs.length;
    const base = Math.floor(Math.max(owed, 0) / n);
    const rem = Math.max(owed, 0) - base * n;
    return rs.map((r, i) => ({ ...r, amount: String(base + (i < rem ? 1 : 0)) }));
  });

  const submitEdit = async () => {
    setError('');
    if (!reason.trim()) { setError('Alasan wajib diisi.'); return; }
    if (amount <= 0) { setError('Jumlah kasbon harus lebih dari 0.'); return; }
    if (!form.details.trim() || !form.sending_method.trim() || !form.fund_source_account_id) {
      setError('Keterangan, metode pengiriman dan akun sumber dana wajib diisi.'); return;
    }
    if (processed && owed < 0) { setError(`Jumlah tidak boleh kurang dari yang sudah terpotong (${fmtIDR(deductedSum)}).`); return; }
    const sendRows = owed === 0 ? [] : rows;
    if (owed > 0 && rowsSum !== owed) { setError(`Total cicilan harus ${fmtIDR(owed)}.`); return; }
    const months = sendRows.map((r) => r.due_month).sort();
    setSaving(true);
    try {
      await manageKasbon(k.id, {
        amount,
        details: form.details.trim(),
        sending_method: form.sending_method.trim(),
        fund_source_account_id: form.fund_source_account_id,
        resolution_month: months[months.length - 1] || firstOf(k.resolution_month),
        installments: sendRows.map((r) => ({ due_month: r.due_month, amount: Math.round(Number(r.amount || 0)) })),
        reason: reason.trim(),
      });
      onSaved();
    } catch (err) {
      setError(err?.response?.data?.error || 'Gagal menyimpan perubahan kasbon.');
    } finally {
      setSaving(false);
    }
  };

  const submitCancel = async () => {
    setError('');
    if (!reason.trim()) { setError('Alasan wajib diisi.'); return; }
    setSaving(true);
    try {
      await voidKasbon(k.id, reason.trim());
      onSaved();
    } catch (err) {
      setError(err?.response?.data?.error || 'Gagal membatalkan kasbon.');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div style={overlay} onClick={saving ? undefined : onClose}>
      <div className="card" style={modal} onClick={(e) => e.stopPropagation()}>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '0.75rem' }}>
          <h3 style={{ margin: 0 }}>{mode === 'edit' ? 'Ubah' : 'Batalkan'} Kasbon {k.kasbon_number}</h3>
          <button onClick={onClose} disabled={saving} style={{ background: 'none', border: 'none', fontSize: '1.2rem', cursor: 'pointer', color: '#aaa' }}>✕</button>
        </div>

        {error && <div className="error-msg" style={{ marginBottom: '1rem' }}>{error}</div>}

        {mode === 'cancel' ? (
          <div style={{ fontSize: '0.9rem', marginBottom: '1rem', color: '#445' }}>
            {processed ? (
              <>
                Kasbon ini sudah dicairkan. Sisa yang belum terpotong, <strong>{fmtIDR(stillOwedNow)}</strong>, dicatat
                kembali ke akun sumber dana ({k.fund_source_name}) dan cicilan yang belum terpotong dihapus.
                {deductedSum > 0 && <> Potongan gaji yang sudah terjadi ({fmtIDR(deductedSum)}) tetap tercatat lunas.</>}
              </>
            ) : 'Kasbon belum dicairkan — tidak ada dana yang bergerak.'}
          </div>
        ) : (
          <>
            {processed && (
              <div style={{ background: '#fff8e1', border: '1px solid #f9a825', borderRadius: 6, padding: '0.6rem 0.75rem', fontSize: '0.82rem', color: '#7a5200', marginBottom: '1rem' }}>
                Kasbon sudah dicairkan. Perubahan jumlah atau akun sumber dana dicatat sebagai jurnal koreksi.
                {deductedSum > 0 && <> Sudah terpotong {fmtIDR(deductedSum)} ({deducted.map((i) => monthLabel(i.due_month)).join(', ')}) — tidak dapat diubah.</>}
              </div>
            )}
            <div className="form-group">
              <label>Jumlah Kasbon (Rp)</label>
              <CurrencyInput value={form.amount} onChange={(e) => setForm({ ...form, amount: e.target.value })} />
            </div>
            <div className="form-group">
              <label>Keterangan</label>
              <textarea value={form.details} onChange={(e) => setForm({ ...form, details: e.target.value })} rows={2} style={{ width: '100%', resize: 'vertical' }} />
            </div>
            <div className="form-group">
              <label>Metode Pengiriman</label>
              <input value={form.sending_method} onChange={(e) => setForm({ ...form, sending_method: e.target.value })} />
            </div>
            <div className="form-group">
              <label>Akun Kas / Bank</label>
              <select className="select-clean" value={form.fund_source_account_id} onChange={(e) => setForm({ ...form, fund_source_account_id: e.target.value })}>
                <option value="">— Pilih akun —</option>
                {accounts.map((a) => <option key={a.id} value={a.id}>{a.account_number ? `${a.account_number} · ` : ''}{a.name}</option>)}
              </select>
            </div>

            <div className="card" style={{ background: '#fafbfc', marginBottom: '1rem' }}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '0.5rem' }}>
                <p style={{ fontSize: '0.82rem', color: '#667', margin: 0 }}>
                  {processed ? 'Cicilan sisa kasbon' : 'Cicilan'} — total harus {fmtIDR(Math.max(owed, 0))}.
                </p>
                {owed > 0 && (
                  <button type="button" className="btn btn-secondary" onClick={splitEvenly} style={{ whiteSpace: 'nowrap', padding: '0.35rem 0.7rem', fontSize: '0.8rem' }}>Bagi rata</button>
                )}
              </div>
              {owed === 0 ? (
                <div style={{ fontSize: '0.85rem', color: '#1e7e34', marginTop: '0.6rem' }}>Tidak ada sisa — kasbon akan ditandai lunas.</div>
              ) : (
                <>
                  {rows.map((row, idx) => (
                    <div key={idx} style={{ display: 'flex', gap: '0.6rem', alignItems: 'flex-end', marginTop: '0.6rem' }}>
                      <div style={{ flex: 1.2 }}>
                        <label style={{ fontSize: '0.78rem', color: '#667', display: 'block', marginBottom: '0.2rem' }}>Bulan</label>
                        <select className="select-clean" value={row.due_month} onChange={(e) => setRow(idx, { due_month: e.target.value })}>
                          {!monthChoices.includes(row.due_month) && <option value={row.due_month}>{monthLabel(row.due_month)}</option>}
                          {monthChoices.map((m) => <option key={m} value={m}>{monthLabel(m)}</option>)}
                        </select>
                      </div>
                      <div style={{ flex: 1 }}>
                        <label style={{ fontSize: '0.78rem', color: '#667', display: 'block', marginBottom: '0.2rem' }}>Nominal (Rp)</label>
                        <CurrencyInput className="input-clean" value={row.amount} onChange={(e) => setRow(idx, { amount: e.target.value })} />
                      </div>
                      <button type="button" onClick={() => setRows((rs) => rs.filter((_, i) => i !== idx))} disabled={rows.length <= 1} title="Hapus cicilan"
                        style={{ background: 'none', border: '1px solid #e0d4d4', borderRadius: 6, height: '2.3rem', width: '2.3rem', cursor: rows.length <= 1 ? 'not-allowed' : 'pointer', color: rows.length <= 1 ? '#ccc' : '#c5221f', flexShrink: 0 }}>✕</button>
                    </div>
                  ))}
                  <button type="button" className="btn btn-secondary" onClick={addRow} disabled={rows.length >= MAX_REPAYMENT_MONTHS} style={{ marginTop: '0.75rem', fontSize: '0.85rem' }}>+ Tambah cicilan</button>
                  <div style={{ fontSize: '0.85rem', marginTop: '0.75rem', color: rowsSum === owed ? '#1e7e34' : '#c5221f' }}>
                    Total cicilan: {fmtIDR(rowsSum)} / {fmtIDR(owed)}
                  </div>
                </>
              )}
            </div>
          </>
        )}

        <div className="form-group">
          <label>Alasan {mode === 'edit' ? 'perubahan' : 'pembatalan'} (wajib)</label>
          <textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} style={{ width: '100%', resize: 'vertical' }} />
        </div>

        <div style={{ display: 'flex', gap: '0.5rem', marginTop: '1rem' }}>
          {mode === 'edit' ? (
            <button className="btn btn-primary" onClick={submitEdit} disabled={saving} style={{ flex: 1, justifyContent: 'center' }}>
              {saving ? 'Menyimpan…' : 'Simpan Perubahan'}
            </button>
          ) : (
            <button className="btn btn-danger" onClick={submitCancel} disabled={saving} style={{ flex: 1, justifyContent: 'center', background: '#c5221f', color: '#fff' }}>
              {saving ? 'Membatalkan…' : 'Batalkan Kasbon'}
            </button>
          )}
          <button className="btn btn-secondary" onClick={onClose} disabled={saving}>Tutup</button>
        </div>
      </div>
    </div>
  );
}

const overlay = { position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.4)', display: 'flex', alignItems: 'flex-start', justifyContent: 'center', zIndex: 1000, overflowY: 'auto', padding: '2rem 1rem' };
const modal = { width: '620px', maxWidth: '95vw' };

import { useState } from 'react';
import { clearPayrollLineAdjustment, setPayrollLineAdjustment } from '../../../api';
import { fmtIDR } from '../../../format';
import { fmtDate, numVal } from './shared';

// Every cut on a payroll line: the total up front, the breakdown behind a
// toggle. Kasbon, leave/Alpha, half day and late/early can be overridden with
// a reason (payroll_line_adjustments); restoring returns to the system figure.
// A kasbon cut lower than what is due moves the rest to next month at close.
const fmtHours = (h) => Number(h || 0).toLocaleString('id-ID', { maximumFractionDigits: 2 });

export function DeductionsPanel({ data, editable, onChanged }) {
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState(null); // kind being edited
  const [amount, setAmount] = useState('');
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const line = data.line;
  const adjustments = Object.fromEntries((data.adjustments || []).map((a) => [a.kind, a]));
  const deductionComps = (data.components || []).filter((c) => c.type === 'deduction' && numVal(c.amount) !== 0);
  const installments = data.installments || [];
  const alphaDays = numVal(line.alpha_unpaid_days);
  const alphaAmt = numVal(line.alpha_deduction);

  const rows = [
    {
      kind: 'kasbon', label: 'Kasbon', amount: numVal(line.kasbon_deduction),
      detail: installments.length > 0
        ? `Cicilan jatuh tempo: ${installments.map((i) => `${fmtDate(i.due_month)} ${fmtIDR(i.amount)}`).join(', ')} · sisa kasbon ${fmtIDR(data.kasbon_outstanding)}`
        : `Tidak ada cicilan jatuh tempo · sisa kasbon ${fmtIDR(data.kasbon_outstanding || 0)}`,
      hint: 'Jika dipotong kurang dari cicilan, sisanya dipindah ke bulan berikutnya saat periode ditutup.',
    },
    {
      kind: 'unpaid_leave', label: 'Libur Tanpa Gaji / Alpha', amount: numVal(line.unpaid_leave_deduction),
      detail: `${numVal(line.unpaid_leave_days)} hari (Sabtu/Minggu 2×) × ${fmtIDR(line.daily_rate)}`
        + (alphaDays > 0 ? ` · termasuk Alpha ${alphaDays} hari ${fmtIDR(alphaAmt)}` : ''),
    },
    {
      kind: 'half_day', label: 'Setengah Hari', amount: numVal(line.half_day_deduction),
      detail: `${fmtHours(line.half_day_hours)} jam × ${fmtIDR(line.overtime_hourly_rate)}/jam`,
    },
    {
      kind: 'attendance_cut', label: 'Telat / Pulang Awal', amount: numVal(line.attendance_cut_deduction),
      detail: `${fmtHours(numVal(line.attendance_cut_minutes) / 60)} jam (blok 15 menit)`,
    },
  ];
  const compTotal = numVal(line.component_deduction_total);
  const total = rows.reduce((s, r) => s + r.amount, 0) + compTotal;
  const overriddenCount = Object.keys(adjustments).length;

  const startEdit = (r) => {
    setEditing(r.kind); setAmount(String(r.amount)); setNote(adjustments[r.kind]?.note || ''); setError('');
  };

  const save = async () => {
    if (!note.trim()) { setError('Alasan wajib diisi.'); return; }
    setBusy(true); setError('');
    try {
      await setPayrollLineAdjustment(line.id, editing, { amount: Math.max(0, Math.round(Number(amount) || 0)), note: note.trim() });
      setEditing(null);
      await onChanged();
    } catch (err) {
      setError(err?.response?.data?.error || 'Gagal menyimpan potongan');
    } finally {
      setBusy(false);
    }
  };

  const restore = async (kind) => {
    setBusy(true); setError('');
    try { await clearPayrollLineAdjustment(line.id, kind); await onChanged(); }
    catch (err) { setError(err?.response?.data?.error || 'Gagal mengembalikan potongan'); }
    finally { setBusy(false); }
  };

  return (
    <section style={{ marginBottom: 16 }}>
      <h3 style={{ fontSize: 14, color: '#667', margin: '0 0 6px' }}>Potongan</h3>
      <button type="button" onClick={() => setOpen((o) => !o)}
        style={{ width: '100%', display: 'flex', justifyContent: 'space-between', alignItems: 'center', background: '#fdf3f2', border: '1px solid #f1c6c2', borderRadius: 8, padding: '10px 12px', cursor: 'pointer', fontSize: 14 }}>
        <span>
          Total Potongan{overriddenCount > 0 && <span style={{ marginLeft: 8, fontSize: 11, color: '#a06800', background: '#fff8e1', border: '1px solid #f9a825', borderRadius: 10, padding: '1px 7px' }}>{overriddenCount} disesuaikan</span>}
        </span>
        <span style={{ display: 'flex', gap: 10, alignItems: 'center' }}>
          <strong style={{ color: '#c5221f' }}>−{fmtIDR(total)}</strong>
          <span style={{ fontSize: 12, color: '#889' }}>{open ? 'Tutup ▴' : 'Rincian ▾'}</span>
        </span>
      </button>

      {open && (
        <div style={{ border: '1px solid #eceef3', borderTop: 0, borderRadius: '0 0 8px 8px', padding: '4px 12px 10px' }}>
          {error && <div style={{ background: '#fce8e6', color: '#c5221f', padding: 8, borderRadius: 6, margin: '8px 0', fontSize: 12 }}>{error}</div>}
          {rows.map((r) => {
            const adj = adjustments[r.kind];
            return (
              <div key={r.kind} style={{ padding: '8px 0', borderBottom: '1px solid #f1f2f6' }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                  <span style={{ fontSize: 13, fontWeight: 600 }}>{r.label}</span>
                  <span style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
                    <span style={{ fontSize: 13, color: r.amount > 0 ? '#c5221f' : '#889' }}>{r.amount > 0 ? `−${fmtIDR(r.amount)}` : fmtIDR(0)}</span>
                    {editable && editing !== r.kind && (
                      <button type="button" disabled={busy} onClick={() => startEdit(r)}
                        style={{ background: '#fff', border: '1px solid #ccd', borderRadius: 6, fontSize: 11, padding: '3px 8px', cursor: 'pointer' }}>Ubah</button>
                    )}
                  </span>
                </div>
                <div style={{ fontSize: 11, color: '#889', marginTop: 2 }}>{r.detail}</div>
                {adj && (
                  <div style={{ fontSize: 11, color: '#7a5200', background: '#fff8e1', borderRadius: 4, padding: '4px 6px', marginTop: 4, display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                    <span>Disesuaikan{adj.updated_by_name ? ` oleh ${adj.updated_by_name}` : ''} — hitungan sistem {fmtIDR(adj.calculated_amount)} · “{adj.note}”</span>
                    {editable && (
                      <button type="button" disabled={busy} onClick={() => restore(r.kind)}
                        style={{ background: 'none', border: 0, color: '#a06800', fontSize: 11, cursor: 'pointer', textDecoration: 'underline', whiteSpace: 'nowrap' }}>Kembalikan</button>
                    )}
                  </div>
                )}
                {editing === r.kind && (
                  <div style={{ marginTop: 6, background: '#f6f7fa', borderRadius: 6, padding: 8 }}>
                    {r.hint && <div style={{ fontSize: 11, color: '#667', marginBottom: 6 }}>{r.hint}</div>}
                    <input type="number" min="0" value={amount} onChange={(e) => setAmount(e.target.value)}
                      style={{ width: '100%', padding: 6, borderRadius: 6, border: '1px solid #ccd', marginBottom: 6 }} />
                    <input type="text" placeholder="Alasan perubahan (wajib)" value={note} onChange={(e) => setNote(e.target.value)}
                      style={{ width: '100%', padding: 6, borderRadius: 6, border: '1px solid #ccd', marginBottom: 6 }} />
                    <div style={{ display: 'flex', gap: 6, justifyContent: 'flex-end' }}>
                      <button type="button" disabled={busy} onClick={() => setEditing(null)}
                        style={{ background: '#fff', border: '1px solid #ccd', borderRadius: 6, fontSize: 12, padding: '4px 10px', cursor: 'pointer' }}>Batal</button>
                      <button type="button" disabled={busy} onClick={save}
                        style={{ background: '#1a73e8', color: '#fff', border: 0, borderRadius: 6, fontSize: 12, padding: '4px 10px', cursor: 'pointer' }}>{busy ? 'Menyimpan…' : 'Simpan'}</button>
                    </div>
                  </div>
                )}
              </div>
            );
          })}
          {deductionComps.map((c) => (
            <div key={c.id} style={{ padding: '8px 0', borderBottom: '1px solid #f1f2f6', display: 'flex', justifyContent: 'space-between' }}>
              <span style={{ fontSize: 13 }}>{c.name} <span style={{ fontSize: 11, color: '#889' }}>(komponen gaji)</span></span>
              <span style={{ fontSize: 13, color: '#c5221f' }}>−{fmtIDR(c.amount)}</span>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

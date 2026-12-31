import { createLeaveRequest, cancelLeaveRequest, approveLeaveRequest } from '../../api';

import { todayWIB } from '../../time';
// Leave rules shared by every leave form; the server is authoritative.
// Allowance: 4 days per payroll period (Sat/Sun cost 2), no carry-over.
// Cuti is approved on save; other types wait for a manager. When the allowance
// is used up, HR may still save it (a field correction) after confirming and
// giving a reason, until the period's payroll is closed.
// Backdated requests must be confirmed.

export const WEEKEND_COST = 2;

// Today on the WIB calendar, whatever zone the browser is in (toISOString()
// would report yesterday before 07:00 WIB; the browser's own date is wrong off WIB).
export function todayLocal() {
  return todayWIB();
}

export const isBackdated = (startDate) => !!startDate && startDate < todayLocal();

const MONTHS_ID = ['Jan', 'Feb', 'Mar', 'Apr', 'Mei', 'Jun', 'Jul', 'Agu', 'Sep', 'Okt', 'Nov', 'Des'];
export const fmtMonth = (ym) => {
  const [y, m] = ym.split('-').map(Number);
  return `${MONTHS_ID[m - 1]} ${y}`;
};

// periodOf returns the allowance period label for a date; mirrors service.LeavePeriodOf.
export function periodOf(date, cutoff) {
  let [y, m, d] = date.slice(0, 10).split('-').map(Number);
  if (cutoff > 0 && d > cutoff) {
    m += 1;
    if (m > 12) { m = 1; y += 1; }
  }
  return `${y}-${String(m).padStart(2, '0')}`;
}

const fmtDayMonth = (iso) => {
  const [, m, d] = iso.split('-').map(Number);
  return `${d} ${MONTHS_ID[m - 1]}`;
};

// fmtPeriodRange labels a balance's dates, e.g. "26 Okt – 25 Nov". Empty when
// the balance carries no period bounds.
export const fmtPeriodRange = (b) =>
  b?.period_start && b?.period_end ? `${fmtDayMonth(b.period_start)} – ${fmtDayMonth(b.period_end)}` : '';

function backdatedMessage(startDate, autoApproved) {
  const label = new Date(startDate + 'T00:00:00').toLocaleDateString('id-ID', { day: 'numeric', month: 'long', year: 'numeric' });
  return `Tanggal mulai (${label}) sudah lewat.\n\n`
    + (autoApproved
      ? 'Libur ini akan ditandai MUNDUR TANGGAL dan langsung berlaku.'
      : 'Perencanaan tenaga kerja tidak boleh diubah mundur tanggal tanpa izin. '
        + 'Pengajuan ini akan ditandai MUNDUR TANGGAL dan baru berlaku setelah '
        + 'disetujui manajer/pemilik.')
    + '\n\nLanjutkan pengajuan?';
}

// defaultCancelFrom mirrors service.DefaultCancelFrom: the first day a
// cancellation gives back — today for leave in progress, otherwise the start.
export function defaultCancelFrom(startDate, endDate) {
  const today = todayLocal();
  const start = (startDate || '').slice(0, 10), end = (endDate || '').slice(0, 10);
  return start > today || end < today ? start : today;
}

// cancelLeave cancels a leave request from cancelFrom on (approved leave only;
// days before it stay taken). A date before today asks for confirmation first.
// Resolves null when the user backs out.
export async function cancelLeave(id, note, cancelFrom) {
  const backdated = !!cancelFrom && cancelFrom < todayLocal();
  if (backdated) {
    const label = new Date(cancelFrom + 'T00:00:00').toLocaleDateString('id-ID', { day: 'numeric', month: 'long', year: 'numeric' });
    if (!window.confirm(`Pembatalan berlaku mundur mulai ${label}.\n\n`
      + 'Jatah libur hari-hari tersebut dikembalikan. Hari yang sudah lewat dihitung ulang dari absensi: '
      + 'ada absen → Hadir, tanpa absen → Alpa.\n\nLanjutkan pembatalan?')) return null;
  }
  const opts = cancelFrom ? { cancel_from: cancelFrom, confirm_backdated: backdated } : {};
  return cancelLeaveRequest(id, note, opts);
}

// overQuotaShortfall reads a 409 'quota_exceeded' answer the user may override.
const overQuotaShortfall = (err) => {
  const d = err?.response?.data;
  return d?.code === 'quota_exceeded' && d.can_override ? d : null;
};

// askOverQuota shows that the employee has no allowance left and asks whether
// to save anyway. Resolves the reason to send, or null when the user backs out.
export function askOverQuota(data, reason = '') {
  const lines = (data.shortfalls || []).map(s =>
    `• Periode ${s.period_start} s/d ${s.period_end}: sisa ${Math.max(s.quota_days - s.used_days, 0)} hari, `
    + `dibutuhkan ${s.needed_days} hari → melebihi jatah ${s.over_days} hari`);
  if (!window.confirm('Karyawan tidak punya sisa jatah libur.\n\n' + lines.join('\n')
    + '\n\nTetap simpan agar data sesuai kejadian di lapangan? Kelebihan jatah dicatat di log dan dinilai saat '
    + 'evaluasi (jumlah hari masuk; sisa jatah tidak diuangkan). Bila ini tukar hari libur, batalkan juga libur di '
    + 'tanggal semula agar jatah kembali seimbang.')) return null;
  let r = (reason || '').trim();
  while (!r) {
    const v = window.prompt('Alasan menyimpan melebihi jatah (wajib):', '');
    if (v === null) return null;
    r = v.trim();
  }
  return r;
}

// submitLeaveRequest prompts before a backdated request and before saving over
// the allowance; resolves null when the user backs out.
export async function submitLeaveRequest(form, { autoApproved = false } = {}) {
  let payload = { ...form, confirm_backdated: false };
  if (isBackdated(form.start_date)) {
    if (!window.confirm(backdatedMessage(form.start_date, autoApproved))) return null;
    payload.confirm_backdated = true;
  }
  for (;;) {
    try {
      const r = await createLeaveRequest(payload);
      return r.data;
    } catch (err) {
      if (!payload.confirm_backdated && err?.response?.data?.code === 'backdated_requires_confirmation') {
        if (!window.confirm(backdatedMessage(form.start_date, autoApproved))) return null;
        payload = { ...payload, confirm_backdated: true };
        continue;
      }
      const over = !payload.confirm_over_quota && overQuotaShortfall(err);
      if (over) {
        const reason = askOverQuota(over, payload.reason);
        if (reason === null) return null;
        payload = { ...payload, reason, confirm_over_quota: true };
        continue;
      }
      throw err;
    }
  }
}

// approveLeave approves one request, offering to approve it over the allowance
// when that is what stands in the way (the note doubles as the reason).
// Resolves the axios response, or null when the user backs out.
export async function approveLeave(id, note) {
  try {
    return await approveLeaveRequest(id, note);
  } catch (err) {
    const over = overQuotaShortfall(err);
    if (!over) throw err;
    const reason = askOverQuota(over, note);
    if (reason === null) return null;
    return approveLeaveRequest(id, reason, { confirm_over_quota: true });
  }
}

// estimateCostByMonth ignores closed days and check-ins, so the server's figure can only be lower.
export function estimateCostByMonth(start, end, cutoff = 0) {
  const out = {};
  const s = new Date(start + 'T00:00:00'), e = new Date(end + 'T00:00:00');
  if (isNaN(s) || isNaN(e) || e < s) return out;
  for (const d = new Date(s); d <= e; d.setDate(d.getDate() + 1)) {
    const iso = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
    const ym = periodOf(iso, cutoff);
    const wd = d.getDay();
    out[ym] = (out[ym] || 0) + (wd === 0 || wd === 6 ? WEEKEND_COST : 1);
  }
  return out;
}

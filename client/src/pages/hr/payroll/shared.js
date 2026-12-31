import { fmtTime as fmtWIBTime } from '../../../time';

export function classifyBank(name) {
  const s = (name || '').toLowerCase();
  if (s.includes('bca') || s.includes('central asia')) return 'BCA';
  if (s.includes('mandiri')) return 'Mandiri';
  return 'Lainnya';
}

export function saveBlob(data, filename) {
  const url = window.URL.createObjectURL(new Blob([data]));
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.URL.revokeObjectURL(url);
}

export const STATUS_LABELS = { open: 'Terbuka', closed: 'Ditutup', paid: 'Dibayar' };

export const fmtMonth = (d) => d ? new Date(d).toLocaleDateString('id-ID', { month: 'long', year: 'numeric' }) : '-';

export const fmtDate = (d) => d ? new Date(d).toLocaleDateString('id-ID', { day: '2-digit', month: 'short', year: 'numeric' }) : '-';

export const numVal = (n) => Number(n ?? 0);

// `get` returns null for no value (sorted last); `numeric` columns open highest-first.
export const SORT_COLUMNS = {
  name:                   { numeric: false, get: (l) => l.employee_name || '' },
  position:               { numeric: false, get: (l) => l.position_name || '' },
  branch:                 { numeric: false, get: (l) => l.branch_name || '' },
  base_salary:            { numeric: true,  get: (l) => numVal(l.base_salary) },
  allowance_total:        { numeric: true,  get: (l) => numVal(l.allowance_total) },
  bonus_total:            { numeric: true,  get: (l) => numVal(l.bonus_total) },
  overtime:               { numeric: true,  get: (l) => numVal(l.overtime_amount) + numVal(l.overtime_hourly_amount) },
  kasbon_deduction:       { numeric: true,  get: (l) => numVal(l.kasbon_deduction) },
  unpaid_leave_deduction: { numeric: true,  get: (l) => numVal(l.unpaid_leave_deduction) },
  attendance_cut_deduction: { numeric: true, get: (l) => numVal(l.attendance_cut_deduction) },
  net_pay:                { numeric: true,  get: (l) => numVal(l.net_pay) },
  performance_score:      { numeric: true,  get: (l) => (l.performance_score === null || l.performance_score === undefined ? null : Number(l.performance_score)) },
  reviewed:               { numeric: true,  get: (l) => (l.reviewed ? 1 : 0) },
};

// Empty values sink in both directions; employee name breaks ties.
export function sortLines(lines, sort, order) {
  const col = SORT_COLUMNS[sort] || SORT_COLUMNS.name;
  const dir = order === 'desc' ? -1 : 1;
  return [...lines].sort((a, b) => {
    const va = col.get(a);
    const vb = col.get(b);
    const emptyA = va === null || va === '';
    const emptyB = vb === null || vb === '';
    if (emptyA || emptyB) {
      if (emptyA && emptyB) return 0;
      return emptyA ? 1 : -1;
    }
    const cmp = col.numeric ? va - vb : String(va).localeCompare(String(vb), 'id');
    if (cmp !== 0) return cmp * dir;
    return String(a.employee_name || '').localeCompare(String(b.employee_name || ''), 'id');
  });
}

export const fmtTime = (iso) => fmtWIBTime(iso) || '—';

export const fmtMin = (m) => (m ? `${m} mnt` : '—');

export function calcAmounts(line, mult, overtimeDays, overtimeHours, holidayDays, components) {
  if (!line || !mult) return null;
  const overtimeAmt = Math.round(Number(overtimeDays) * Number(line.daily_rate) * mult.overtime);
  const overtimeHourlyAmt = Math.round(Number(overtimeHours) * Number(line.overtime_hourly_rate) * mult.overtime);
  // A holiday worked pays a normal day; its uang makan is doubled and the extra
  // (days × uang makan × (multiplier − 1)) is handed out in cash — outside gross/net.
  // Mirrors service.HolidayMealExtra.
  const holidayAmt = Math.round(Number(holidayDays) * Number(line.public_holiday_rate || 0) * Math.max(mult.holiday - 1, 0));
  const allowTotal = components.filter(c => c.type === 'allowance').reduce((s, c) => s + (Number(c.amount) || 0), 0);
  const bonusTotal = components.filter(c => c.type === 'bonus').reduce((s, c) => s + (Number(c.amount) || 0), 0);
  // daily_allowance is paid in cash, outside gross/net.
  const dailyPaidTotal = components.filter(c => c.type === 'daily_allowance').reduce((s, c) => s + (Number(c.amount) || 0), 0) + holidayAmt;
  // Allowance days not taken, paid at base / 26 (service.UnusedLeavePay).
  const unusedLeaveAmt = Number(line.unused_leave_amount || 0);
  const gross = Number(line.base_salary) + allowTotal + bonusTotal + overtimeAmt + overtimeHourlyAmt + unusedLeaveAmt;
  const deductions = Number(line.component_deduction_total) + Number(line.kasbon_deduction) + Number(line.unpaid_leave_deduction) + Number(line.half_day_deduction || 0) + Number(line.attendance_cut_deduction || 0);
  const net = gross - deductions;
  return { overtimeAmt, overtimeHourlyAmt, holidayAmt, unusedLeaveAmt, allowTotal, bonusTotal, gross, deductions, net, dailyPaidTotal };
}

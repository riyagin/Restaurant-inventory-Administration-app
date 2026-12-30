// "Tukar Libur": still leave for every rule, but approved after the day had
// passed (plans changed on the field) — shown apart so it is not mistaken for
// leave that was planned ahead (attendance_records.is_leave_swap).
export const LEAVE_SWAP_META = {
  label: 'Tukar Libur', bg: '#e0f2f1', color: '#00695c', border: '#26a69a',
  title: 'Libur yang dicatat setelah harinya lewat (Alpa/masuk diubah menjadi libur). Dihitung sebagai libur.',
};
export const isLeaveSwap = (r) => r?.status === 'leave' && !!r?.is_leave_swap;
export const statusLabelOf = (r, labels) => (isLeaveSwap(r) ? LEAVE_SWAP_META.label : (labels[r?.status] || r?.status || '-'));

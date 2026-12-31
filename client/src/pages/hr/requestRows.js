import { useEffect, useState } from 'react';

// Shared by Pengajuan (Requests.jsx) and Persetujuan (Approvals.jsx): turns a
// row of GET /api/hr/requests into what the tables render.

export const fmtDate = (d) => d ? new Date(d).toLocaleDateString('id-ID', { day: '2-digit', month: 'short', year: 'numeric' }) : '-';

const KEY_PREFIX = { leave: 'leave', overtime: 'ot', shift: 'shift', permission: 'perm', attendance: 'att' };

// Ubah Status Kehadiran: the requested kind, and the day's status when filed.
const ATT_KIND_LABEL = { present: 'Hadir', late: 'Terlambat', no_punch: 'Hadir Tanpa Absen', absent: 'Alpa', shift: 'Atur Shift' };
const ATT_PREV_LABEL = { present: 'Hadir', absent: 'Alpa', holiday: 'Libur Nasional', closed: 'Cabang Tutup', leave: 'Libur' };
export const rowKey = (type, id) => `${KEY_PREFIX[type]}-${id}`;

export const PAGE_SIZE = 25;

export function normRequest(r) {
  const base = {
    key: rowKey(r.type, r.id), id: r.id, type: r.type,
    employee_name: r.employee_name, employee_code: r.employee_code,
    photo_path: r.photo_path, face_photo_path: r.face_photo_path,
    current_score: r.current_score ?? null,
    branch_name: r.branch_name ?? null,
    branch_id: r.branch_id ?? null,
    sortDate: r.date,
    periodLabel: fmtDate(r.date),
    status: r.status,
    is_backdated: r.is_backdated,
    reason: r.reason,
  };
  switch (r.type) {
    case 'leave':
      return {
        ...base,
        periodLabel: `${fmtDate(r.date)} – ${fmtDate(r.end_date)}`,
        start_date: r.date, end_date: r.end_date,
        detail: `${r.day_count} hari`,
        subtitle: r.leave_type_name + (r.is_paid === false ? ' (tanpa gaji)' : ''),
      };
    case 'overtime':
      return { ...base, detail: `${Number(r.hours).toFixed(1)} jam`, subtitle: r.reason || '—' };
    case 'permission':
      return { ...base, detail: r.permit_label, subtitle: r.reason };
    case 'shift': {
      const code = (name, sc) => (name ? `${name} (${sc})` : 'tanpa shift');
      return {
        ...base,
        detail: r.shift_code || 'hapus',
        subtitle: `${code(r.prev_shift_name, r.prev_shift_code)} → ${code(r.shift_name, r.shift_code)}`
          + (r.division_name ? ` · ${r.division_name}` : '')
          + (r.requested_by_username ? ` · oleh ${r.requested_by_username}` : ''),
        expired: r.expired,
      };
    }
    case 'attendance': {
      const times = r.att_check_in ? ` ${r.att_check_in}${r.att_check_out ? `–${r.att_check_out}` : ''}` : '';
      const shift = r.shift_name
        ? ` · shift ${r.prev_shift_name ? `${r.prev_shift_name} → ` : ''}${r.shift_name} (${r.shift_code})`
        : '';
      return {
        ...base,
        detail: ATT_KIND_LABEL[r.att_kind] || r.att_kind,
        subtitle: `${ATT_PREV_LABEL[r.att_prev_status] || 'Tidak ada catatan'} → ${ATT_KIND_LABEL[r.att_kind] || r.att_kind}${times}${shift}`
          + (r.requested_by_username ? ` · oleh ${r.requested_by_username}` : ''),
      };
    }
    default:
      return base;
  }
}

// The search box's text, settled: updates `delay` ms after the last keystroke
// so typing a name does not fire one request per letter.
export function useDebounced(value, delay = 300) {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setSettled(value), delay);
    return () => clearTimeout(t);
  }, [value, delay]);
  return settled;
}

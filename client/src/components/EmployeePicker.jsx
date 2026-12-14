import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { getEmployees } from '../api';
import PersonAvatar from './PersonAvatar';
import EmployeeRefCard from './EmployeeRefCard';

const MAX_RESULTS = 10;
const DEBOUNCE_MS = 250;
const MENU_MAX_HEIGHT = 340;

const subLine = (e) => [e.employee_code, e.position_name, e.branch_name].filter(Boolean).join(' · ');

/**
 * EmployeePicker — type-to-search employee field with photos.
 *
 * Searches the server as you type (name or code) and shows at most the top 10
 * matches, so the roster is never loaded whole and the list never grows past
 * ten rows. The suggestions float in a portal over the page, so they neither
 * push the layout down nor get clipped inside a scrolling modal.
 *
 * Props:
 *   value      employee id ('' = none)
 *   onChange   (id, employee|null) => void
 *   params     extra list filters, e.g. { branch_id }. Defaults to active
 *              employees; pass { status: 'all' } to include everyone.
 *   placeholder / disabled / allowClear / required / id
 *   showPhoto  show the chosen employee's photo under the field, large enough
 *              to check it is the right person (request forms)
 */
export default function EmployeePicker({
  value = '',
  onChange,
  params,
  placeholder = 'Cari nama atau kode karyawan…',
  disabled = false,
  allowClear = true,
  required = false,
  id,
  showPhoto = false,
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [results, setResults] = useState([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  const [cursor, setCursor] = useState(0);
  // The employee object for `value`; ignored once it no longer matches.
  const [resolved, setSelected] = useState(null);
  const selected = value && resolved && String(resolved.id) === String(value) ? resolved : null;
  const [menuPos, setMenuPos] = useState(null);
  const boxRef = useRef(null);
  const inputRef = useRef(null);
  const menuRef = useRef(null);

  const paramsKey = JSON.stringify(params || {});

  // Resolve the selected employee when the value comes from outside (a preset,
  // a reset) — through the list endpoint, so a branch-scoped user can too.
  useEffect(() => {
    if (!value || selected) return;
    let live = true;
    getEmployees({ id: value, status: 'all', limit: 1 })
      .then((r) => { if (live) setSelected(r.data?.data?.[0] || null); })
      .catch(() => {});
    return () => { live = false; };
  }, [value]); // eslint-disable-line react-hooks/exhaustive-deps

  // Search while open; debounced, and a stale answer never replaces a newer one.
  useEffect(() => {
    if (!open) return;
    let live = true;
    const t = setTimeout(() => {
      setLoading(true);
      getEmployees({ status: 'active', ...JSON.parse(paramsKey), q: query.trim() || undefined, limit: MAX_RESULTS })
        .then((r) => { if (live) { setResults((r.data?.data || []).slice(0, MAX_RESULTS)); setTotal(r.data?.total || 0); setCursor(0); } })
        .catch(() => { if (live) { setResults([]); setTotal(0); } })
        .finally(() => { if (live) setLoading(false); });
    }, DEBOUNCE_MS);
    return () => { live = false; clearTimeout(t); };
  }, [open, query, paramsKey]);

  // Place the menu under the field, or above it when there is no room below.
  const place = useCallback(() => {
    const el = boxRef.current;
    if (!el) return;
    const r = el.getBoundingClientRect();
    const below = window.innerHeight - r.bottom - 8;
    const above = r.top - 8;
    const up = below < Math.min(MENU_MAX_HEIGHT, 220) && above > below;
    setMenuPos({
      left: r.left,
      width: Math.max(r.width, 280),
      top: up ? undefined : r.bottom + 4,
      bottom: up ? window.innerHeight - r.top + 4 : undefined,
      maxHeight: Math.min(MENU_MAX_HEIGHT, up ? above : below),
    });
  }, []);

  useLayoutEffect(() => {
    if (!open) return;
    place();
    window.addEventListener('resize', place);
    window.addEventListener('scroll', place, true);
    return () => {
      window.removeEventListener('resize', place);
      window.removeEventListener('scroll', place, true);
    };
  }, [open, place]);

  const close = useCallback(() => { setOpen(false); setQuery(''); }, []);

  useEffect(() => {
    if (!open) return;
    const onDown = (e) => {
      if (boxRef.current?.contains(e.target) || menuRef.current?.contains(e.target)) return;
      close();
    };
    document.addEventListener('mousedown', onDown);
    return () => document.removeEventListener('mousedown', onDown);
  }, [open, close]);

  useEffect(() => {
    if (!open || !menuRef.current) return;
    menuRef.current.querySelector('[data-cursor="true"]')?.scrollIntoView({ block: 'nearest' });
  }, [cursor, open]);

  const pick = (emp) => {
    setSelected(emp);
    onChange?.(emp ? emp.id : '', emp);
    close();
    inputRef.current?.blur();
  };

  const onKeyDown = (e) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (!open) { setOpen(true); return; }
      const n = results.length;
      if (n) setCursor((c) => (e.key === 'ArrowDown' ? (c + 1) % n : (c - 1 + n) % n));
    } else if (e.key === 'Enter') {
      if (open && results[cursor]) { e.preventDefault(); pick(results[cursor]); }
    } else if (e.key === 'Escape') {
      if (open) { e.preventDefault(); close(); }
    } else if (e.key === 'Backspace' && !query && selected && allowClear) {
      pick(null);
    }
  };

  const showSelected = !open && selected;

  return (
    <div className="ss emp-picker" ref={boxRef}>
      <div className={`ss-control${open ? ' open' : ''}${disabled ? ' disabled' : ''}`}>
        {showSelected && (
          <span className="emp-picker-avatar">
            <PersonAvatar name={selected.full_name} facePhotoPath={selected.face_photo_path} photoPath={selected.photo_path} size={24} />
          </span>
        )}
        <input
          id={id}
          ref={inputRef}
          className="ss-input"
          disabled={disabled}
          required={required && !value}
          autoComplete="off"
          role="combobox"
          aria-expanded={open}
          aria-autocomplete="list"
          value={open ? query : (selected ? `${selected.full_name} (${selected.employee_code})` : '')}
          placeholder={placeholder}
          onFocus={() => { setOpen(true); setCursor(0); }}
          onChange={(e) => { setQuery(e.target.value); setOpen(true); }}
          onKeyDown={onKeyDown}
        />
        {allowClear && selected && !disabled && (
          <button type="button" className="ss-clear" aria-label="Hapus pilihan"
            onMouseDown={(e) => { e.preventDefault(); pick(null); }}>×</button>
        )}
        <span className="ss-caret" aria-hidden="true">▾</span>
      </div>

      {open && menuPos && createPortal(
        <div
          className="ss-menu emp-picker-menu"
          ref={menuRef}
          role="listbox"
          style={{ position: 'fixed', right: 'auto', ...menuPos }}
        >
          {results.length === 0 && (
            <div className="ss-empty">{loading ? 'Mencari…' : 'Karyawan tidak ditemukan'}</div>
          )}
          {results.map((emp, i) => (
            <button
              key={emp.id}
              type="button"
              role="option"
              aria-selected={String(emp.id) === String(value)}
              data-cursor={i === cursor ? 'true' : undefined}
              className={`emp-option${i === cursor ? ' cursor' : ''}${String(emp.id) === String(value) ? ' selected' : ''}`}
              onMouseEnter={() => setCursor(i)}
              onMouseDown={(e) => { e.preventDefault(); pick(emp); }}
            >
              <PersonAvatar name={emp.full_name} facePhotoPath={emp.face_photo_path} photoPath={emp.photo_path} size={36} />
              <span className="emp-option-text">
                <span className="ss-option-label">{emp.full_name}</span>
                <span className="ss-option-sub">{subLine(emp)}</span>
              </span>
            </button>
          ))}
          {total > results.length && (
            <div className="emp-picker-hint">{MAX_RESULTS} teratas dari {total} — ketik untuk mempersempit</div>
          )}
        </div>,
        document.body,
      )}
      {showPhoto && selected && <EmployeeRefCard employee={selected} extra={[selected.position_name, selected.branch_name].filter(Boolean).join(' · ')} />}
    </div>
  );
}

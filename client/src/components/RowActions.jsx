// A row's actions behind one gear button. Tables used to carry two to five
// buttons per row (Edit · Hapus · Riwayat …), which made every row as wide as
// its longest toolbar and buried the data. The menu is portalled to <body> with
// fixed positioning so a scrolling .table-wrap or a modal can't clip it.
//
// items: array of
//   { label, onClick }            — a button
//   { label, to }                 — a router link
//   { label, href, download }     — a plain link (file downloads)
//   + optional danger, disabled, title
// Falsy entries are skipped, so callers can write `cond && { … }`.
import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { Link } from 'react-router-dom';
import Icon from './Icon';

const GAP = 4;

export default function RowActions({ items, label = 'Aksi', disabled = false }) {
  const list = (items || []).filter(Boolean);
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState(null);
  const btnRef = useRef(null);
  const menuRef = useRef(null);
  const menuId = useId();

  const close = useCallback((refocus) => {
    setOpen(false);
    setPos(null);
    if (refocus) btnRef.current?.focus();
  }, []);

  // Anchor under the gear, right-aligned; flip above when the viewport runs out.
  const place = useCallback(() => {
    const btn = btnRef.current, menu = menuRef.current;
    if (!btn) return;
    const r = btn.getBoundingClientRect();
    const h = menu?.offsetHeight || 0;
    const w = menu?.offsetWidth || 0;
    const below = window.innerHeight - r.bottom;
    const top = below < h + GAP + 8 && r.top > h + GAP ? r.top - h - GAP : r.bottom + GAP;
    const left = Math.max(8, Math.min(r.right - w, window.innerWidth - w - 8));
    setPos({ top, left });
  }, []);

  useLayoutEffect(() => { if (open) place(); }, [open, place]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e) => {
      if (menuRef.current?.contains(e.target) || btnRef.current?.contains(e.target)) return;
      close(false);
    };
    document.addEventListener('mousedown', onDown);
    window.addEventListener('resize', place);
    window.addEventListener('scroll', place, true);
    return () => {
      document.removeEventListener('mousedown', onDown);
      window.removeEventListener('resize', place);
      window.removeEventListener('scroll', place, true);
    };
  }, [open, place, close]);

  // Focus the first usable item once, when the menu is first placed — not on
  // every reposition, or scrolling with the menu open would steal focus back.
  const placed = pos !== null;
  useEffect(() => {
    if (open && placed) menuRef.current?.querySelector('[role="menuitem"]:not([aria-disabled="true"])')?.focus({ preventScroll: true });
  }, [open, placed]);

  if (list.length === 0) return null;

  const onMenuKey = (e) => {
    const nodes = [...menuRef.current.querySelectorAll('[role="menuitem"]:not([aria-disabled="true"])')];
    const i = nodes.indexOf(document.activeElement);
    if (e.key === 'Escape') { e.preventDefault(); close(true); }
    else if (e.key === 'Tab') close(false);
    else if (e.key === 'ArrowDown') { e.preventDefault(); nodes[(i + 1) % nodes.length]?.focus(); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); nodes[(i - 1 + nodes.length) % nodes.length]?.focus(); }
    else if (e.key === 'Home') { e.preventDefault(); nodes[0]?.focus(); }
    else if (e.key === 'End') { e.preventDefault(); nodes[nodes.length - 1]?.focus(); }
  };

  const renderItem = (it, i) => {
    const cls = `row-actions-item${it.danger ? ' danger' : ''}`;
    const common = { key: i, role: 'menuitem', className: cls, title: it.title, tabIndex: -1 };
    if (it.disabled) {
      return <span {...common} aria-disabled="true">{it.label}</span>;
    }
    if (it.to) {
      return <Link {...common} to={it.to} onClick={() => close(false)}>{it.label}</Link>;
    }
    if (it.href) {
      return (
        <a {...common} href={it.href} download={it.download} target={it.target} rel={it.target ? 'noreferrer' : undefined}
          onClick={() => close(false)}>{it.label}</a>
      );
    }
    return (
      <button {...common} type="button" onClick={(e) => { close(true); it.onClick?.(e); }}>
        {it.label}
      </button>
    );
  };

  return (
    <>
      <button
        ref={btnRef}
        type="button"
        className="row-actions-btn"
        aria-label={label}
        title={label}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        disabled={disabled}
        onClick={(e) => { e.stopPropagation(); open ? close(false) : setOpen(true); }}
        onKeyDown={(e) => { if (e.key === 'ArrowDown' && !open) { e.preventDefault(); setOpen(true); } }}
      >
        <Icon name="gear" size={16} />
      </button>
      {open && createPortal(
        <div
          ref={menuRef}
          id={menuId}
          role="menu"
          aria-label={label}
          className="row-actions-menu"
          // Hidden for the first frame, until it has been measured and placed.
          style={{ top: pos?.top ?? 0, left: pos?.left ?? 0, visibility: pos ? 'visible' : 'hidden' }}
          onKeyDown={onMenuKey}
          onClick={(e) => e.stopPropagation()}
        >
          {list.map(renderItem)}
        </div>,
        document.body,
      )}
    </>
  );
}

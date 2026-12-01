// Text search input with a magnifier glyph. The caller debounces the value
// (see useDebounced in pages/hr/requestRows.js) before querying.
export default function SearchBox({ value, onChange, placeholder = 'Cari nama, kode karyawan, alasan…', label = 'Cari' }) {
  return (
    <div style={{ position: 'relative', flex: '1 1 220px', maxWidth: 320 }}>
      <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="#889" strokeWidth="2" strokeLinecap="round"
        style={{ position: 'absolute', left: 10, top: '50%', transform: 'translateY(-50%)', pointerEvents: 'none' }} aria-hidden="true">
        <circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" />
      </svg>
      <input type="search" value={value} onChange={e => onChange(e.target.value)} placeholder={placeholder}
        aria-label={label}
        style={{ width: '100%', padding: '0.5rem 0.5rem 0.5rem 2rem', border: '1px solid #d4d9e2', borderRadius: 6, boxSizing: 'border-box', margin: 0 }} />
    </div>
  );
}

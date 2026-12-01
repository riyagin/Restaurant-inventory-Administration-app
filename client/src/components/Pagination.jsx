// Page navigation in the style of the invoice list: first / prev / numbered
// pages around the current one / next / last. Renders nothing for one page.
export default function Pagination({ page, totalPages, onChange, total, limit }) {
  if (totalPages <= 1) return null;
  const from = (page - 1) * limit + 1;
  const to = Math.min(total, page * limit);

  const pages = Array.from({ length: totalPages }, (_, i) => i + 1)
    .filter(p => p === 1 || p === totalPages || Math.abs(p - page) <= 2)
    .reduce((acc, p, idx, arr) => {
      if (idx > 0 && p - arr[idx - 1] > 1) acc.push('…');
      acc.push(p);
      return acc;
    }, []);

  return (
    <nav className="pagination" aria-label="Navigasi halaman" style={{ padding: '0.75rem 1rem' }}>
      <span className="pagination-info">{from}–{to} dari {total}</span>
      <div className="pagination-pages">
        <button className="page-btn" onClick={() => onChange(1)} disabled={page === 1} aria-label="Halaman pertama">«</button>
        <button className="page-btn" onClick={() => onChange(page - 1)} disabled={page === 1}>‹ Sebelumnya</button>
        {pages.map((p, idx) => p === '…'
          ? <span key={`e${idx}`} className="page-ellipsis">…</span>
          : <button key={p} className="page-btn" aria-current={p === page ? 'page' : undefined}
              aria-label={`Halaman ${p}`} onClick={() => onChange(p)}>{p}</button>)}
        <button className="page-btn" onClick={() => onChange(page + 1)} disabled={page === totalPages}>Berikutnya ›</button>
        <button className="page-btn" onClick={() => onChange(totalPages)} disabled={page === totalPages} aria-label="Halaman terakhir">»</button>
      </div>
    </nav>
  );
}

import axios from 'axios';
import { reportConnectionDown, reportConnectionUp, classifyConnectionError } from './connection';

// Runtime API base URL, fetched from a file served next to the SPA so a VPS can
// be repointed without a rebuild. This is a top-level await: if it throws, the
// module never finishes evaluating and the app renders a blank page. So failure
// falls back to a same-origin /api and flags the connection as down — the
// ConnectionError overlay can then explain it instead of showing nothing.
let apiBaseUrl = '/api';
try {
  const config = await fetch('/config.json').then(r => r.json());
  // Strip trailing slashes: several calls join paths by hand
  // (`${apiBaseUrl}/auth/login`), and "…/api/" would yield "/api//auth/login",
  // which the Go router answers with a plain 404.
  if (config?.apiBaseUrl) apiBaseUrl = String(config.apiBaseUrl).replace(/\/+$/, '') || '/api';
} catch (err) {
  reportConnectionDown('config', `Gagal memuat /config.json — ${err?.message || 'tidak dapat dijangkau'}`);
}

export const API_BASE_URL = apiBaseUrl;

const api = axios.create({ baseURL: apiBaseUrl });

/**
 * URL for an uploaded file (receipt photo, employee photo, company logo).
 *
 * The database stores a **bare filename**, not a path — `invoice-<id>-<ts>.jpg`
 * — so it needs the `/uploads/` segment and a separator before it resolves.
 * Everything that renders an upload should go through here rather than
 * assembling the URL by hand.
 *
 * The host is derived from the API base so it follows /config.json: same-origin
 * in production (where nginx serves /uploads/), and the dev server's origin
 * locally. A path that is already absolute is passed through untouched.
 */
export const uploadUrl = (path) => {
  if (!path) return '';
  if (/^https?:\/\//i.test(path)) return path;
  const file = String(path).replace(/^\/*(uploads\/)?/i, '');
  const origin = apiBaseUrl.replace(/\/api\/?$/, '');
  return `${origin}/uploads/${file}`;
};

// Cheap liveness probe used by the ConnectionError page's retry button. Skips
// the shared instance's interceptors deliberately: a failed retry should not
// re-trigger the refresh/redirect machinery, only report up or down.
export const checkHealth = () => axios.get(`${apiBaseUrl}/health`, { timeout: 8000 });

api.interceptors.request.use((config) => {
  const token = localStorage.getItem('token');
  if (token) config.headers.Authorization = `Bearer ${token}`;
  return config;
});

// The refresh token lives in an httpOnly cookie scoped to /api/auth, so page
// scripts never see it. Auth calls must send credentials: in development the
// API is on another port, and without them the browser neither stores nor
// sends the cookie.
const authRequest = (path, data) =>
  axios.post(`${apiBaseUrl}/auth/${path}`, data, { withCredentials: true });

function clearSession() {
  localStorage.removeItem('token');
  localStorage.removeItem('user');
  invalidateReference();
}

// Reference lists (branches, divisions, positions) are read by dozens of pages
// and change rarely, so one request serves every page for a few minutes. A
// mutation through this module invalidates its list at once; the TTL covers
// edits made by other users. Each caller gets its own copy of the array, so a
// page that sorts its list in place cannot reorder another page's.
const REFERENCE_TTL_MS = 5 * 60 * 1000;
const referenceCache = new Map(); // key → { at, promise }

function cachedReference(key, load) {
  const hit = referenceCache.get(key);
  if (!hit || Date.now() - hit.at > REFERENCE_TTL_MS) {
    const promise = load().catch((err) => {
      referenceCache.delete(key); // never cache a failure
      throw err;
    });
    referenceCache.set(key, { at: Date.now(), promise });
  }
  return referenceCache.get(key).promise.then((res) => ({
    ...res,
    data: Array.isArray(res.data) ? [...res.data] : res.data,
  }));
}

export function invalidateReference(...keys) {
  if (keys.length === 0) referenceCache.clear();
  else keys.forEach((k) => referenceCache.delete(k));
}

// Wraps a mutation so the lists it changes are refetched on next read.
const invalidating = (keys, fn) => async (...args) => {
  try {
    return await fn(...args);
  } finally {
    invalidateReference(...keys);
  }
};

// One retry covers the race between tabs: each refresh rotates the cookie, so a
// tab whose request went out just before another tab's rotation landed is
// refused. By the time it retries, the browser holds the new cookie.
async function requestRefresh() {
  try {
    return await authRequest('refresh');
  } catch (err) {
    if (err.response?.status !== 401) throw err;
    await new Promise(r => setTimeout(r, 400));
    return authRequest('refresh');
  }
}

let isRefreshing = false;
let refreshQueue = [];

api.interceptors.response.use(
  (res) => {
    // Any successful round-trip proves the backend is reachable again.
    reportConnectionUp();
    return res;
  },
  async (err) => {
    const original = err.config;

    // Connectivity failures are app-wide, not page-specific: surface them on the
    // overlay. Ordinary HTTP errors (404/422/…) fall through to the caller.
    const conn = classifyConnectionError(err);
    if (conn) {
      reportConnectionDown(conn.kind, conn.detail);
      return Promise.reject(err);
    }

    if (err.response?.status === 401 && !original._retry) {
      if (isRefreshing) {
        // Queue this request to retry once the in-flight refresh completes.
        return new Promise((resolve, reject) => {
          refreshQueue.push({ resolve, reject });
        }).then(token => {
          original.headers.Authorization = `Bearer ${token}`;
          return api(original);
        });
      }

      original._retry = true;
      isRefreshing = true;

      try {
        const res = await requestRefresh();
        const { token, user } = res.data;
        localStorage.setItem('token', token);
        localStorage.setItem('user', JSON.stringify(user));
        refreshQueue.forEach(q => q.resolve(token));
        refreshQueue = [];
        original.headers.Authorization = `Bearer ${token}`;
        return api(original);
      } catch {
        refreshQueue.forEach(q => q.reject(err));
        refreshQueue = [];
        clearSession();
        window.location.href = '/login';
        return Promise.reject(err);
      } finally {
        isRefreshing = false;
      }
    }
    return Promise.reject(err);
  }
);

export function getUser() {
  try { return JSON.parse(localStorage.getItem('user')); } catch { return null; }
}

// Login and logout bypass the shared instance: a 401 from the login form is a
// wrong password to show on the page, not an expired session to refresh.
export const login = async (data) => {
  const res = await authRequest('login', data);
  invalidateReference();
  return res;
};

// Best-effort: revokes the access token and the refresh cookie on the server.
// The local session is cleared whatever the outcome.
export async function logout() {
  const token = localStorage.getItem('token');
  try {
    await axios.post(`${apiBaseUrl}/auth/logout`, null, {
      withCredentials: true,
      headers: token ? { Authorization: `Bearer ${token}` } : {},
    });
  } catch { /* the session is cleared locally either way */ }
  clearSession();
}

export const getUsers = () => api.get('/users');
export const createUser = (data) => api.post('/users', data);
export const updateUser = (id, data) => api.put(`/users/${id}`, data);
export const deleteUser = (id) => api.delete(`/users/${id}`);

export const getItems = (params) => api.get('/items', { params });
export const getItem = (id) => api.get(`/items/${id}`);
export const createItem = (data) => api.post('/items', data);
export const updateItem = (id, data) => api.put(`/items/${id}`, data);
export const deleteItem = (id) => api.delete(`/items/${id}`);
export const getItemHistory   = (id) => api.get(`/items/${id}/history`);
export const getItemLastPrice = (id, params) => api.get(`/items/${id}/last-price`, { params });
// Everything the stock-item history page needs in one call: on-hand stock per
// warehouse, purchase invoice lines, dispatch usage, monthly/per-type rollups.
export const getItemStockDetail = (id) => api.get(`/items/${id}/stock-detail`);
// Purchase-price breakdown for an item: rolled up per unit, per vendor and per
// month, plus the raw invoice lines behind those numbers.
export const getItemPriceHistory = (id, params) => api.get(`/items/${id}/price-history`, { params });

export const getInventory = (params) => api.get('/inventory', { params });
export const getInventoryCount = (params) => api.get('/inventory/count', { params });
// One delivery's whole life: what arrived, what was taken out of it, what is
// left. Distinct from getStockHistory, which interleaves every delivery of the
// same item and so cannot say whether *this* batch was used up.
export const getLotHistory = (lotId) => api.get(`/inventory/lots/${lotId}/history`);
// Fetch every inventory lot matching the filters. The /inventory endpoint is
// paginated (max 200 rows/page), so callers that need the full set (stock
// opname sheet, dispatch item picker) must page through — a single call would
// silently truncate to the first 25 lots.
//
// Zero-stock rows are excluded by default. The endpoint itself defaults to
// include_empty=true, which is right for the Inventory browsing page ("what do
// we need to buy?") but wrong for every caller of this helper: the stock opname
// sheet and the dispatch/transfer pickers are working lists of what is actually
// on hand, and depleted lots plus lot-less items (which carry a NULL id) only
// pad them out with rows you cannot act on. Pass include_empty: 'true'
// explicitly if a caller ever does want the wider set.
export const getAllInventory = async (params = {}) => {
  const limit = 200;
  const all = [];
  for (let page = 1; ; page++) {
    const { data } = await getInventory({ include_empty: 'false', ...params, limit, page });
    all.push(...data);
    if (data.length < limit) break;
  }
  return all;
};
export const getInventoryRecord = (id) => api.get(`/inventory/${id}`);
export const createInventoryRecord = (data) => api.post('/inventory', data);
export const updateInventoryRecord = (id, data) => api.put(`/inventory/${id}`, data);
export const deleteInventoryRecord = (id) => api.delete(`/inventory/${id}`);

export const getWarehouses = () => api.get('/warehouses');
export const createWarehouse = (data) => api.post('/warehouses', data);
export const updateWarehouse = (id, data) => api.put(`/warehouses/${id}`, data);
export const deleteWarehouse = (id) => api.delete(`/warehouses/${id}`);

export const getVendors = () => api.get('/vendors');
export const createVendor = (data) => api.post('/vendors', data);
export const updateVendor = (id, data) => api.put(`/vendors/${id}`, data);
export const deleteVendor = (id) => api.delete(`/vendors/${id}`);
export const getVendorHistory = (id) => api.get(`/vendors/${id}/history`);
// Vendor transfer accounts — a vendor may be paid to any number of destinations
export const getVendorBankAccounts = (id) => api.get(`/vendors/${id}/bank-accounts`);
export const createVendorBankAccount = (id, data) => api.post(`/vendors/${id}/bank-accounts`, data);
export const updateVendorBankAccount = (id, bankId, data) => api.put(`/vendors/${id}/bank-accounts/${bankId}`, data);
export const deleteVendorBankAccount = (id, bankId) => api.delete(`/vendors/${id}/bank-accounts/${bankId}`);

// `branch_id` annotates rather than filters: every account still comes back, each
// carrying `owner_branch_id` plus — when a branch is named — the share of its
// balance traceable to that branch and the share traceable to nobody. Filtering
// server-side would hand the client a tree it cannot rebuild.
export const getAccounts = (params) => api.get('/accounts', { params });
export const getAccountLedger = (id, params) => api.get(`/accounts/${id}/ledger`, { params });
export const createAccount = (data) => api.post('/accounts', data);
export const updateAccount = (id, data) => api.put(`/accounts/${id}`, data);
export const deleteAccount = (id) => api.delete(`/accounts/${id}`);

export const getStockHistory = (itemId, params) => api.get(`/stock-history/${itemId}`, { params });

export const getStockOpname = () => api.get('/stock-opname');
export const getStockOpnameById = (id) => api.get(`/stock-opname/${id}`);
export const createStockOpname = (data) => api.post('/stock-opname', data);
export const updateStockOpname = (id, data) => api.put(`/stock-opname/${id}`, data);

export const getStockOpnameDrafts = () => api.get('/stock-opname/drafts');
export const createStockOpnameDraft = (data) => api.post('/stock-opname/drafts', data);
export const updateStockOpnameDraft = (id, data) => api.put(`/stock-opname/drafts/${id}`, data);
export const deleteStockOpnameDraft = (id) => api.delete(`/stock-opname/drafts/${id}`);

export const getInvoices = (params) => api.get('/invoices', { params });
export const getInvoice = (id) => api.get(`/invoices/${id}`);
export const createInvoice = (data) => api.post('/invoices', data);
export const updateInvoice = (id, data) => api.put(`/invoices/${id}`, data);
export const deleteInvoice = (id) => api.delete(`/invoices/${id}`);
export const uploadInvoicePhoto = (id, file) => {
  const form = new FormData();
  form.append('photo', file);
  return api.post(`/invoices/${id}/photo`, form, { headers: { 'Content-Type': 'multipart/form-data' } });
};
export const deleteInvoicePhoto = (id) => api.delete(`/invoices/${id}/photo`);
export const payInvoice = (id, data) => api.post(`/invoices/${id}/pay`, data);

export const getStockTransfers = () => api.get('/stock-transfers');
export const getStockTransferGroup = (id) => api.get(`/stock-transfers/group/${id}`);
export const createStockTransfer = (data) => api.post('/stock-transfers', data);
export const updateStockTransfer = (groupId, data) => api.put(`/stock-transfers/group/${groupId}`, data);
export const deleteStockTransfer = (groupId) => api.delete(`/stock-transfers/group/${groupId}`);

// A branch change can create or drop its divisions too, so both lists go.
export const getBranches = () => cachedReference('branches', () => api.get('/branches'));
export const createBranch = invalidating(['branches', 'divisions'], (data) => api.post('/branches', data));
export const updateBranch = invalidating(['branches', 'divisions'], (id, data) => api.put(`/branches/${id}`, data));
export const deleteBranch = invalidating(['branches', 'divisions'], (id) => api.delete(`/branches/${id}`));

// ── Kas cabang: Pembelanjaan Harian, Kas Kecil, Setoran ─────────────────────
// The branch's cash side. Spending leaves the box, counts observe it, setoran
// moves money in and out of it — the three only reconcile together.
export const getDailyPurchases = (params) => api.get('/daily-purchases', { params });
export const getDailyPurchase = (id) => api.get(`/daily-purchases/${id}`);
export const createDailyPurchase = (data) => api.post('/daily-purchases', data);
export const cancelDailyPurchase = (id, reason) => api.post(`/daily-purchases/${id}/cancel`, { reason });

// Templates carry the skeleton of a repeating shopping run — branch, warehouse,
// and the lines in their usual units. Deliberately no quantities or prices;
// those are the two fields that must be checked on every run.
export const getDailyPurchaseTemplates = () => api.get('/daily-purchase-templates');
export const createDailyPurchaseTemplate = (data) => api.post('/daily-purchase-templates', data);
export const updateDailyPurchaseTemplate = (id, data) => api.put(`/daily-purchase-templates/${id}`, data);
export const deleteDailyPurchaseTemplate = (id) => api.delete(`/daily-purchase-templates/${id}`);

export const getPettyCashDay = (date) => api.get('/petty-cash', { params: { date } });
export const getPettyCashHistory = (params) => api.get('/petty-cash/history', { params });
export const getPettyCashAccounts = () => api.get('/petty-cash/accounts');
export const recordPettyCashOpening = (data) => api.post('/petty-cash/opening', data);
export const recordPettyCashClosing = (data) => api.post('/petty-cash/closing', data);

// Pelacakan Kas — the branch till, as opposed to the petty cash box. Income
// comes from the POS import (split by payment method), outgoings from setoran
// and cash-settled invoices; only the two counts are typed by hand.
export const getCashTrackingDay = (date) => api.get('/cash-tracking', { params: { date } });
export const getCashTrackingHistory = (params) => api.get('/cash-tracking/history', { params });
export const getPOSSettlement = (params) => api.get('/cash-tracking/settlement', { params });
export const getCashDrawerAccounts = () => api.get('/cash-tracking/drawer-accounts');
export const setCashDrawerAccount = (id, isCashDrawer) =>
  api.put(`/cash-tracking/drawer-accounts/${id}`, { is_cash_drawer: isCashDrawer });
export const recordCashDayOpening = (data) => api.post('/cash-tracking/opening', data);
export const recordCashDayClosing = (data) => api.post('/cash-tracking/closing', data);

export const getCashDeposits = (params) => api.get('/cash-deposits', { params });
export const createCashDeposit = (data) => api.post('/cash-deposits', data);
export const cancelCashDeposit = (id, reason) => api.post(`/cash-deposits/${id}/cancel`, { reason });

// Only the unfiltered list is cached; a filtered request always goes out.
export const getDivisions = (params) =>
  params && Object.keys(params).length
    ? api.get('/divisions', { params })
    : cachedReference('divisions', () => api.get('/divisions'));
export const createDivision = invalidating(['divisions'], (data) => api.post('/divisions', data));
export const updateDivision = invalidating(['divisions'], (id, data) => api.put(`/divisions/${id}`, data));
export const deleteDivision = invalidating(['divisions'], (id) => api.delete(`/divisions/${id}`));

export const getDivisionCategories = (params) => api.get('/division-categories', { params });
export const createDivisionCategory = (data) => api.post('/division-categories', data);
export const deleteDivisionCategory = (id) => api.delete(`/division-categories/${id}`);

// Expense categories — subaccounts under a division's operational expense
// account. Not to be confused with division categories above, which are POS
// revenue labels.
export const getExpenseCategories = (params) => api.get('/expense-categories', { params });
export const createExpenseCategory = (data) => api.post('/expense-categories', data);
export const deleteExpenseCategory = (id) => api.delete(`/expense-categories/${id}`);

// Beban Operasional — the branch's standing bills (listrik, air, sewa), booked
// to the sub-accounts under its system-owned Operasional division. Distinct from
// the two above again: those route what a division *buys*, these are the costs
// of keeping the place open, and they have their own screen under Admin.
export const getOperationalExpenses = (params) => api.get('/operational-expenses', { params });
export const createOperationalExpense = (data) => api.post('/operational-expenses', data);
export const updateOperationalExpense = (id, data) => api.put(`/operational-expenses/${id}`, data);
export const cancelOperationalExpense = (id, reason) => api.post(`/operational-expenses/${id}/cancel`, { reason });
// Annual rent payments with their month-by-month amortization schedule.
export const getAnnualRents = (params) => api.get('/operational-expenses/annual', { params });
export const getOperationalExpenseCategories = (params) => api.get('/operational-expense-categories', { params });
export const createOperationalExpenseCategory = (data) => api.post('/operational-expense-categories', data);
export const deleteOperationalExpenseCategory = (id) => api.delete(`/operational-expense-categories/${id}`);

export const getDispatches = () => api.get('/dispatches');
export const getDispatch = (id) => api.get(`/dispatches/${id}`);
export const createDispatch = (data) => api.post('/dispatches', data);
export const updateDispatch = (id, data) => api.put(`/dispatches/${id}`, data);
export const deleteDispatch = (id) => api.delete(`/dispatches/${id}`);

export const getSales = (params) => api.get('/sales', { params });
export const createSale = (data) => api.post('/sales', data);
export const deleteSale = (id) => api.delete(`/sales/${id}`);

export const parsePosXlsx    = (formData) => api.post('/pos-import/parse', formData, { headers: { 'Content-Type': 'multipart/form-data' } });
export const confirmPosImport = (data) => api.post('/pos-import/confirm', data);
export const getPosImports    = () => api.get('/pos-import');
export const deletePosImport  = (id)  => api.delete(`/pos-import/${id}`);
export const getPosImportAudit = (batchId) => api.get(`/pos-import/batches/${batchId}`);

export const getRecipes = () => api.get('/recipes');
export const getRecipe = (id) => api.get(`/recipes/${id}`);
export const createRecipe = (data) => api.post('/recipes', data);
export const updateRecipe = (id, data) => api.put(`/recipes/${id}`, data);
export const deleteRecipe = (id) => api.delete(`/recipes/${id}`);

export const getProductions = () => api.get('/productions');
export const createProduction = (data) => api.post('/productions', data);

export const getInvoiceTemplates = () => api.get('/invoice-templates');
export const createInvoiceTemplate = (data) => api.post('/invoice-templates', data);
export const updateInvoiceTemplate = (id, data) => api.put(`/invoice-templates/${id}`, data);
export const deleteInvoiceTemplate = (id) => api.delete(`/invoice-templates/${id}`);

export const getDispatchTemplates = () => api.get('/dispatch-templates');
export const createDispatchTemplate = (data) => api.post('/dispatch-templates', data);
export const updateDispatchTemplate = (id, data) => api.put(`/dispatch-templates/${id}`, data);
export const deleteDispatchTemplate = (id) => api.delete(`/dispatch-templates/${id}`);

export const getActivityLog = (params) => api.get('/activity-log', { params });
export const exportActivityLog = (params) => api.get('/activity-log/export', { params, responseType: 'blob' });
export const deleteActivityLog = (before_date) => api.delete('/activity-log', { data: { before_date } });

export const getStats = (params) => api.get('/stats', { params });
export const getDailySalesByBranch = (date) => api.get('/stats/daily-sales', { params: { date } });
export const getStockFlow = (params) => api.get('/stats/stock-flow', { params });

export const getExpenseReport = (params) => api.get('/expense-report', { params });

export const getInventoryValueReport = (params) => api.get('/reports/inventory-value', { params });
export const getExpenseSummaryReport  = (params) => api.get('/reports/expense-summary', { params });
export const getFinancialReport       = (params)  => api.get('/reports/financial', { params });
export const getProfitLossByBranch    = (params)  => api.get('/reports/profit-loss-by-branch', { params });
export const getProfitLossPeriodic    = (params)  => api.get('/reports/profit-loss-periodic', { params });
export const getCashSummaryReport     = (params)  => api.get('/reports/cash-summary', { params });

export const getPriceChangesReport    = (params)  => api.get('/reports/price-changes', { params });
export const getUsageTrendReport      = (params)  => api.get('/reports/usage-trend', { params });
export const getStockMovementReport   = (params)  => api.get('/reports/stock-movement', { params });

export const getDailyReport           = (params) => api.get('/reports/daily', { params });
// Utilities over time, bucketed by the month each bill covers rather than by
// when it was paid — see handler.OperationalExpenses for why that differs from
// every other report here.
export const getOperationalExpenseReport = (params) => api.get('/reports/operational-expenses', { params });
export const getAccountAdjustments    = (params) => api.get('/account-adjustments', { params });
export const createAccountAdjustment  = (data)   => api.post('/account-adjustments', data);
export const createAccountTransfer    = (data)   => api.post('/account-adjustments/transfer', data);

export const getEnumerations    = ()     => api.get('/enumerations');
export const createEnumeration  = (data) => api.post('/enumerations', data);
export const deleteEnumeration  = (id)   => api.delete(`/enumerations/${id}`);

// ── HR: Karyawan & Jabatan ──────────────────────────────────────────────────
export const getEmployees   = (params) => api.get('/hr/employees', { params });
// The list endpoint is paginated and caps `limit` at 100, so a picker that wants
// the whole roster has to page through it — a single call silently truncates
// once there are more than 100 employees.
export const getAllEmployees = async (params = {}) => {
  const all = [];
  for (let page = 1; ; page += 1) {
    const { data } = await api.get('/hr/employees', { params: { ...params, page, limit: 100 } });
    const rows = data?.data || [];
    all.push(...rows);
    if (rows.length === 0 || all.length >= (data?.total ?? all.length)) return all;
  }
};
export const getContractAlerts = (params) => api.get('/hr/employees/contract-alerts', { params });
export const getEmployee    = (id)     => api.get(`/hr/employees/${id}`);
export const createEmployee = (data)   => api.post('/hr/employees', data);
export const updateEmployee = (id, data) => api.put(`/hr/employees/${id}`, data);
export const transitionEmployeeToPermanent = (id, data) => api.post(`/hr/employees/${id}/transition-permanent`, data);
export const resignEmployee = (id, data) => api.post(`/hr/employees/${id}/resign`, data);
export const deleteEmployee = (id)     => api.delete(`/hr/employees/${id}`);
export const uploadEmployeePhoto = (id, file) => {
  const form = new FormData();
  form.append('photo', file);
  return api.post(`/hr/employees/${id}/photo`, form, { headers: { 'Content-Type': 'multipart/form-data' } });
};
export const deleteEmployeePhoto = (id) => api.delete(`/hr/employees/${id}/photo`);
// Removes the face embedding + all attendance face photos (non-active employees only).
export const deleteEmployeeFaceData = (id) => api.delete(`/hr/employees/${id}/face`);

export const getPositions   = () => cachedReference('positions', () => api.get('/hr/positions'));
export const createPosition = invalidating(['positions'], (data) => api.post('/hr/positions', data));
export const updatePosition = invalidating(['positions'], (id, data) => api.put(`/hr/positions/${id}`, data));
export const deletePosition = invalidating(['positions'], (id) => api.delete(`/hr/positions/${id}`));

// ── HR: Dokumen (generator PKWT/PKWTT/SP/Paklaring + arsip dokumen karyawan) ──
// format = 'docx' | 'pdf'; returns a blob for the browser to download.
export const generateHrDocument = (data, format = 'docx') =>
  api.post(`/hr/documents/generate?format=${format}`, data, { responseType: 'blob' });
// Nomor surat berjalan: GET hanya melihat (tidak menaikkan counter), POST
// mengambil nomor untuk dokumen yang benar-benar dibuat lalu menaikkannya.
// Template ketentuan kontrak (PKWT/PKWTT) yang dapat dipakai ulang antar
// karyawan dengan peran serupa.
export const getContractTemplates   = (params) => api.get('/hr/contract-templates', { params });
export const createContractTemplate = (data)   => api.post('/hr/contract-templates', data);
export const updateContractTemplate = (id, data) => api.put(`/hr/contract-templates/${id}`, data);
export const deleteContractTemplate = (id)     => api.delete(`/hr/contract-templates/${id}`);
export const peekHrDocumentNumber    = (params) => api.get('/hr/documents/next-number', { params });
export const reserveHrDocumentNumber = (params) => api.post('/hr/documents/next-number', null, { params });
export const getEmployeeDocuments   = (id) => api.get(`/hr/employees/${id}/documents`);
export const uploadEmployeeDocument = (id, formData) =>
  api.post(`/hr/employees/${id}/documents`, formData, { headers: { 'Content-Type': 'multipart/form-data' } });
export const downloadEmployeeDocument = (id, docId) =>
  api.get(`/hr/employees/${id}/documents/${docId}/download`, { responseType: 'blob' });
export const deleteEmployeeDocument = (id, docId) => api.delete(`/hr/employees/${id}/documents/${docId}`);

// ── Tugas Harian & Notifikasi ───────────────────────────────────────────────
// Penyelesaian tugas diturunkan dari data (invoice pembelian / import POS),
// bukan dari centang manual — lihat service/dailytasks.go.
export const getDailyTasks      = (params) => api.get('/tasks/daily', { params });
export const getPendingTasks    = (params) => api.get('/tasks/pending', { params });
export const completeDailyTask  = (data)   => api.post('/tasks/daily/complete', data);
export const getTaskDefinitions = ()       => api.get('/tasks/definitions');
export const createTaskDefinition = (data)     => api.post('/tasks/definitions', data);
export const updateTaskDefinition = (id, data) => api.put(`/tasks/definitions/${id}`, data);
export const deleteTaskDefinition = (id)       => api.delete(`/tasks/definitions/${id}`);
export const getNotifications   = () => api.get('/notifications');

// ── HR: KPI Staff (diukur dari tugas harian) ────────────────────────────────
export const getStaffKpis   = ()       => api.get('/hr/kpi');
export const createStaffKpi = (data)   => api.post('/hr/kpi', data);
export const updateStaffKpi = (id, data) => api.put(`/hr/kpi/${id}`, data);
export const deleteStaffKpi = (id)     => api.delete(`/hr/kpi/${id}`);
export const getStaffKpiScores = (params) => api.get('/hr/kpi/scores', { params });

// ── HR: Komponen & Struktur Gaji ────────────────────────────────────────────
export const getWageComponents   = (params) => api.get('/hr/wage-components', { params });
export const createWageComponent = (data)    => api.post('/hr/wage-components', data);
export const updateWageComponent = (id, data) => api.put(`/hr/wage-components/${id}`, data);
export const deleteWageComponent = (id)      => api.delete(`/hr/wage-components/${id}`);

export const getEmployeeWage        = (id) => api.get(`/hr/employees/${id}/wage`);
export const getEmployeeWageHistory = (id) => api.get(`/hr/employees/${id}/wage/history`);
export const createEmployeeWage     = (id, data) => api.post(`/hr/employees/${id}/wage`, data);
// The employee's own overtime multiplier: overtime per hour = hourly rate × this.
export const setEmployeeOvertimeRate = (id, multiplier) => api.put(`/hr/employees/${id}/overtime-rate`, { overtime_multiplier: multiplier });

// Skala grade kinerja: skor bulanan → % dibayar dari komponen yang ikut grade.
export const getPerformanceGrades  = ()       => api.get('/hr/performance-grades');
export const savePerformanceGrades = (grades) => api.put('/hr/performance-grades', { grades });
// Kebijakan HRD settings: payroll cut-off day.
export const getPolicySettings  = ()     => api.get('/hr/policy-settings');
export const savePolicySettings = (data) => api.put('/hr/policy-settings', data);
export const getPayrollSettings  = ()     => api.get('/hr/payroll-settings');
export const savePayrollSettings = (data) => api.put('/hr/payroll-settings', data);
// Policy registry (Aturan Kebijakan): every HR business policy defined in code,
// with its on/off switch, parameters and per-rule mode (enforce | warn | off).
export const getHRPolicies  = ()             => api.get('/hr/policies');
export const getHRPolicy    = (code)         => api.get(`/hr/policies/${encodeURIComponent(code)}`);
export const saveHRPolicy   = (code, data)   => api.put(`/hr/policies/${encodeURIComponent(code)}`, data);

// Template gaji per jabatan: isi awal struktur gaji + terapkan massal.
export const getPositionWageTemplates   = ()                 => api.get('/hr/position-wage-templates');
export const getPositionWageTemplate    = (positionId)       => api.get(`/hr/position-wage-templates/${positionId}`);
export const savePositionWageTemplate   = (positionId, data) => api.put(`/hr/position-wage-templates/${positionId}`, data);
export const deletePositionWageTemplate = (positionId)       => api.delete(`/hr/position-wage-templates/${positionId}`);
export const applyPositionWageTemplate  = (positionId, data) => api.post(`/hr/position-wage-templates/${positionId}/apply`, data);

// ── HR: Impor Massal Karyawan ───────────────────────────────────────────────
export const downloadHrImportTemplate = () => api.get('/hr/import/template', { responseType: 'blob' });
export const exportHrEmployees         = () => api.get('/hr/import/export', { responseType: 'blob' });
export const parseHrImport             = (formData) => api.post('/hr/import/parse', formData, { headers: { 'Content-Type': 'multipart/form-data' } });
export const confirmHrImport           = (data) => api.post('/hr/import/confirm', data);

// ── HR: Absensi / Kehadiran ─────────────────────────────────────────────────
export const getAttendance        = (params) => api.get('/hr/attendance', { params });
// Every active employee with the day's shift, division and arrival state
// (not_arrived | upcoming | arrived | leave | holiday | no_shift). { date?, branch_id? }
export const getAttendanceRoster  = (params) => api.get('/hr/attendance/roster', { params });
export const updateAttendance     = (id, data) => api.put(`/hr/attendance/${id}`, data);
export const reconcileAttendance  = (date) => api.post('/hr/attendance/reconcile', null, { params: { date } });

// Half-day corrections (manual reclassification, no approval)
export const setAttendanceHalfDay   = (id, data) => api.post(`/hr/attendance/${id}/half-day`, data);
export const clearAttendanceHalfDay = (id) => api.delete(`/hr/attendance/${id}/half-day`);

// Present-without-scan correction (came to work but forgot to check in and out)
export const markAttendanceNoPunch  = (id, data) => api.post(`/hr/attendance/${id}/present-no-punch`, data);
export const clearAttendanceNoPunch = (id) => api.delete(`/hr/attendance/${id}/present-no-punch`);
// Ganti shift: the employee worked another shift than rostered (agreed with the
// manager); the day is judged against it and recorded with no penalty.
export const getAttendanceShiftOptions = (id) => api.get(`/hr/attendance/${id}/shift-options`);
export const setAttendanceServedShift  = (id, data) => api.post(`/hr/attendance/${id}/served-shift`, data);
export const clearAttendanceServedShift = (id) => api.delete(`/hr/attendance/${id}/served-shift`);
// Leave changed after the fact (Koreksi Kehadiran): Alpa → Libur, Libur → Masuk kerja.
export const getAttendanceLeaveInfo   = (id) => api.get(`/hr/attendance/${id}/leave`);
export const markAttendanceAsLeave    = (id, data) => api.post(`/hr/attendance/${id}/to-leave`, data);
export const releaseAttendanceLeave   = (id, data) => api.post(`/hr/attendance/${id}/release-leave`, data);
export const releaseLeavePunches      = (data) => api.post('/hr/attendance/release-leave-punches', data);

export const parseFingerprintImport   = (formData) => api.post('/hr/attendance/fingerprint-import/parse', formData, { headers: { 'Content-Type': 'multipart/form-data' } });
export const confirmFingerprintImport = (formData) => api.post('/hr/attendance/fingerprint-import/confirm', formData, { headers: { 'Content-Type': 'multipart/form-data' } });

// Work schedules
export const getWorkSchedules   = () => api.get('/hr/attendance/work-schedules');
export const saveWorkSchedule   = (data) => api.post('/hr/attendance/work-schedules', data);
export const getBranchAttendanceModes = () => api.get('/hr/attendance/branch-modes');
export const setBranchAttendanceMode  = (branchId, data) => api.put(`/hr/attendance/branch-modes/${branchId}`, data);

// Public holidays
export const getPublicHolidays  = () => api.get('/hr/attendance/holidays');
export const createPublicHoliday = (data) => api.post('/hr/attendance/holidays', data);
export const deletePublicHoliday = (id) => api.delete(`/hr/attendance/holidays/${id}`);
// Hari tutup cabang (branch_id null = semua cabang) + libur nasional in one window, for the calendar.
export const getAttendanceCalendar = (from, to) => api.get('/hr/attendance/closures', { params: { from, to } });
export const createBranchClosure  = (data) => api.post('/hr/attendance/closures', data);
export const deleteBranchClosure  = (id) => api.delete(`/hr/attendance/closures/${id}`);

// Attendance devices
export const getAttendanceDevices  = () => api.get('/hr/attendance/devices');
export const createAttendanceDevice = (data) => api.post('/hr/attendance/devices', data);
export const setAttendanceDeviceActive = (id, data) => api.put(`/hr/attendance/devices/${id}`, data);
export const deleteAttendanceDevice = (id) => api.delete(`/hr/attendance/devices/${id}`);

// Face enrollment coverage + device fleet health.
// `days` (optional) sets the trailing window for the check-in source mix.
export const getFaceOverview = (params) => api.get('/hr/attendance/face/overview', { params });
// Employees still missing a stored face embedding. Backed by the `face` filter
// on the employee list endpoint ('not' = no embedding, 'enrolled' = has one).
export const getUnregisteredFaces = (params) => api.get('/hr/employees', { params: { ...params, face: 'not' } });

// ── HR: Evaluasi (Kinerja) ──────────────────────────────────────────────────
// Performance policies
export const getPerformancePolicies   = () => api.get('/hr/performance/policies');
export const createPerformancePolicy  = (data) => api.post('/hr/performance/policies', data);
export const updatePerformancePolicy  = (id, data) => api.put(`/hr/performance/policies/${id}`, data);
export const deletePerformancePolicy  = (id) => api.delete(`/hr/performance/policies/${id}`);
export const exportPerformancePolicies = () => api.get('/hr/performance/policies-export', { responseType: 'blob' });
export const importPerformancePolicies = (formData) => api.post('/hr/performance/policies-import', formData, { headers: { 'Content-Type': 'multipart/form-data' } });

// Scores & breakdown
export const getPerformanceScores     = (params) => api.get('/hr/performance/scores', { params });
export const getEmployeePerformance   = (id, params) => api.get(`/hr/employees/${id}/performance`, { params });
// Last 30 days, as the employee sees it on the kiosk (same server builder).
export const getEmployeeAttendanceHistory = (id) => api.get(`/hr/employees/${id}/attendance-history`);

// Violations & evaluation
export const createPerformanceViolation = (data) => api.post('/hr/performance/violations', data);
export const deletePerformanceViolation = (id, reason) => api.delete(`/hr/performance/violations/${id}`, { params: { reason } });
export const evaluatePerformance        = (from, to) => api.post('/hr/performance/evaluate', null, { params: { from, to } });
export const resetAutoViolations        = (from, to) => api.delete('/hr/performance/violations/auto', { params: { from, to } });
// Penyesuaian Evaluasi: dry-run a month's re-evaluation, then apply it
export const getEvaluationAdjustments   = (month) => api.get('/hr/performance/adjustments', { params: { month } });
export const applyEvaluationAdjustments = (month) => api.post('/hr/performance/adjustments/apply', null, { params: { month } });
// Data Historis (superuser only): backfill pre-system attendance and month scores.
export const getBackfillMonth     = (params) => api.get('/hr/backfill', { params });
export const getBackfillDay       = (params) => api.get('/hr/backfill/day', { params });
export const previewBackfill      = (data)   => api.post('/hr/backfill/preview', data);
export const applyBackfill        = (data)   => api.post('/hr/backfill/apply', data);

// Service Charge pot per branch per month (set before evaluation; payroll pays the shares)
export const getServiceCharge          = (params) => api.get('/hr/service-charge', { params });
export const saveServiceChargePool     = (data) => api.put('/hr/service-charge', data);
export const deleteServiceChargePool   = (branchId, month) => api.delete('/hr/service-charge', { params: { branch_id: branchId, month } });
export const setServiceChargeComponent = (wageComponentId) => api.put('/hr/service-charge/component', { wage_component_id: wageComponentId || null });

// Attendance permits (Izin Masuk Siang / Izin Pulang Awal / Dinas Luar)
export const getAttendancePermissions    = (params) => api.get('/hr/attendance-permissions', { params });
export const createAttendancePermission  = (data) => api.post('/hr/attendance-permissions', data);
export const approveAttendancePermission = (id, note) => api.post(`/hr/attendance-permissions/${id}/approve`, { note });
export const rejectAttendancePermission  = (id, note) => api.post(`/hr/attendance-permissions/${id}/reject`, { note });
export const cancelAttendancePermission  = (id, note) => api.post(`/hr/attendance-permissions/${id}/cancel`, { note });

// Ubah Status Kehadiran (attendance dashboard → Riwayat): an employee's 30 days
// ending `to` (default today) with each day's editability + pending change, and
// the change itself — applied at once for the superuser, else a request for
// Persetujuan. kind: present | late | no_punch | absent | shift; check_in/out
// are HH:MM (WIB); shift_id optional (required for kind 'shift').
export const getAttendanceStatusHistory   = (employeeId, params) => api.get(`/hr/attendance/employees/${employeeId}/history`, { params });
export const createAttendanceStatusRequest = (data) => api.post('/hr/attendance-status-requests', data);
export const approveAttendanceStatusRequest = (id, note) => api.post(`/hr/attendance-status-requests/${id}/approve`, { note });
export const rejectAttendanceStatusRequest  = (id, note) => api.post(`/hr/attendance-status-requests/${id}/reject`, { note });
export const cancelAttendanceStatusRequest  = (id, note) => api.post(`/hr/attendance-status-requests/${id}/cancel`, { note });
// Review of days far outside the shift (very late / very early without a permit)
export const getAttendanceReviewSettings    = () => api.get('/hr/attendance/review-settings');
export const updateAttendanceReviewSettings = (data) => api.put('/hr/attendance/review-settings', data);
export const setAttendanceReviewed          = (id, resolved = true) => api.post(`/hr/attendance/${id}/review`, { resolved });

// ── HR: Libur (Leave Management) ─────────────────────────────────────────────
// Leave types
export const getLeaveTypes    = (params) => api.get('/hr/leave-types', { params });
export const createLeaveType  = (data) => api.post('/hr/leave-types', data);
export const updateLeaveType  = (id, data) => api.put(`/hr/leave-types/${id}`, data);
export const deleteLeaveType  = (id) => api.delete(`/hr/leave-types/${id}`);

// Manpower planning
export const getManpowerPlanning  = (params) => api.get('/hr/manpower-planning', { params });
// Shifts: per-branch definitions + the daily roster. Saving today's roster as a
// non-manager queues a change request instead of applying (response `pending`).
export const getShifts            = (params) => api.get('/hr/shifts', { params });
export const createShift          = (data) => api.post('/hr/shifts', data);
export const updateShift          = (id, data) => api.put(`/hr/shifts/${id}`, data);
export const deleteShift          = (id) => api.delete(`/hr/shifts/${id}`);
export const saveShiftAssignments = (data) => api.put('/hr/shift-assignments', data);
export const getShiftChangeRequests = (params) => api.get('/hr/shift-change-requests', { params });
export const approveShiftChange   = (id, note) => api.post(`/hr/shift-change-requests/${id}/approve`, { note });
export const rejectShiftChange    = (id, note) => api.post(`/hr/shift-change-requests/${id}/reject`, { note });
export const updateEmployeeShiftProfile = (id, data) => api.put(`/hr/employees/${id}/shift-profile`, data);

// Merged leave / overtime / permit / shift requests, paginated + searchable:
// { types: 'leave,overtime', status, branch_id, month, q, sort: 'asc'|'desc', page, limit }
// → { data, page, limit, total }
export const getHRRequests        = (params) => api.get('/hr/requests', { params });

// Leave requests
export const getLeaveRequests     = (params) => api.get('/hr/leave-requests', { params });
export const createLeaveRequest   = (data) => api.post('/hr/leave-requests', data);
// opts: { confirm_over_quota: bool } — see approveLeave in leaveRules.js
export const approveLeaveRequest  = (id, note, opts = {}) => api.post(`/hr/leave-requests/${id}/approve`, { note, ...opts });
export const rejectLeaveRequest   = (id, note) => api.post(`/hr/leave-requests/${id}/reject`, { note });
// opts: { cancel_from: 'YYYY-MM-DD', confirm_backdated: bool } — see cancelLeave in leaveRules.js
export const cancelLeaveRequest   = (id, note, opts = {}) => api.post(`/hr/leave-requests/${id}/cancel`, { note, ...opts });
export const setLeaveDoctorNote   = (id, hasDoctorNote) => api.put(`/hr/leave-requests/${id}/doctor-note`, { has_doctor_note: hasDoctorNote });
export const bulkApproveLeaveRequests = (ids, note) => api.post('/hr/leave-requests/bulk-approve', { ids, note });
export const bulkRejectLeaveRequests  = (ids, note) => api.post('/hr/leave-requests/bulk-reject', { ids, note });

// Queue-wide bulk approval (Persetujuan page). Preview is a dry run that changes
// nothing; approve takes up to 100 previewed { type, id } items per call.
export const previewBulkApproval = ({ types, branch_id, include_backdated }) =>
  api.post('/hr/approvals/bulk-preview', { types, branch_id, include_backdated }, { timeout: 70000 });
export const runBulkApproval = (items, note, include_backdated) =>
  api.post('/hr/approvals/bulk-approve', { items, note, include_backdated }, { timeout: 70000 });

// Monthly paid-leave allowance (4/month, weekend day = 2). getLeaveBalance returns
// { year, default_quota, weekend_cost, months: [{ month, quota_days, used_days,
// unused_days, closed, overridden }], unused_closed_total }.
export const getLeaveBalance        = (id, year) => api.get(`/hr/employees/${id}/leave-balance`, { params: { year } });
// data: { month: 'YYYY-MM', quota_days } — overrides one month's allowance.
export const setLeaveBalanceQuota   = (id, data) => api.put(`/hr/employees/${id}/leave-balance`, data);
// Every active employee's allowance for one month — the unused-leave indicator.
export const getLeaveBalances       = (month) => api.get('/hr/leave-balances', { params: { month } });
export const getEmployeeLeaveRequests = (id) => api.get(`/hr/employees/${id}/leave-requests`);


// ── HR: Dana Kesejahteraan (retirement fund) ───────────────────────────────
export const getWelfareFundEmployee  = (id) => api.get(`/hr/welfare-fund/employees/${id}`);
export const payoutWelfareFund       = (id, data) => api.post(`/hr/welfare-fund/employees/${id}/payout`, data);

// Masa percobaan: tracking + daily cash pay (migration 099).
export const getProbationTracking    = (params) => api.get('/hr/probation', { params });
export const getProbationPayments    = (params) => api.get('/hr/probation/payments', { params });
export const createProbationPayment  = (data) => api.post('/hr/probation/payments', data);
export const cancelProbationPayment  = (id, reason) => api.post(`/hr/probation/payments/${id}/cancel`, { reason });

// ── HR: Kasbon (Cash Advance) ───────────────────────────────────────────────
export const getKasbons      = (params) => api.get('/hr/kasbons', { params });
export const getKasbon       = (id) => api.get(`/hr/kasbons/${id}`);
export const getKasbonOutstanding = () => api.get('/hr/kasbons/outstanding');
export const createKasbon    = (data) => api.post('/hr/kasbons', data);
export const updateKasbon    = (id, data) => api.put(`/hr/kasbons/${id}`, data);
export const approveKasbon   = (id, data) => api.post(`/hr/kasbons/${id}/approve`, data);
export const rejectKasbon    = (id, note) => api.post(`/hr/kasbons/${id}/reject`, { note });
export const cancelKasbon    = (id) => api.post(`/hr/kasbons/${id}/cancel`);
// Manager / superuser: edit or cancel any unsettled kasbon, disbursed ones included.
export const manageKasbon    = (id, data) => api.put(`/hr/kasbons/${id}/manage`, data);
export const voidKasbon      = (id, reason) => api.post(`/hr/kasbons/${id}/void`, { reason });
export const processKasbon   = (id, formData) => api.post(`/hr/kasbons/${id}/process`, formData, { headers: { 'Content-Type': 'multipart/form-data' } });

// For the kasbon detail page: a kasbon's own employee kasbon history is fetched via
// the list filtered by employee_id.
export const getEmployeeKasbons = (employeeId) => api.get('/hr/kasbons', { params: { employee_id: employeeId } });

// ── HR: Overtime Requests ───────────────────────────────────────────────────
export const getOvertimeRequests  = (params) => api.get('/hr/overtime', { params });
export const createOvertimeRequest = (data) => api.post('/hr/overtime', data);
export const deleteOvertimeRequest = (id) => api.delete(`/hr/overtime/${id}`);
export const approveOvertimeRequest = (id, note) => api.post(`/hr/overtime/${id}/approve`, { note });
export const rejectOvertimeRequest  = (id, note) => api.post(`/hr/overtime/${id}/reject`, { note });
export const cancelOvertimeRequest  = (id, note) => api.post(`/hr/overtime/${id}/cancel`, { note });

// ── HR: Payroll (Penggajian) ────────────────────────────────────────────────
export const getPayrollPeriods   = () => api.get('/hr/payroll/periods');
export const createPayrollPeriod = (data) => api.post('/hr/payroll/periods', data);
export const getPayrollPeriod    = (id) => api.get(`/hr/payroll/periods/${id}`);
export const getPayrollLines     = (id, params) => api.get(`/hr/payroll/periods/${id}/lines`, { params });
export const getPayrollLineReview = (lineId) => api.get(`/hr/payroll/lines/${lineId}/review`);
export const reviewPayrollLine   = (lineId, data) => api.post(`/hr/payroll/lines/${lineId}/review`, data);
export const unreviewPayrollLine = (lineId) => api.post(`/hr/payroll/lines/${lineId}/unreview`);
// Override one cut of a line (kind: kasbon | unpaid_leave | half_day | attendance_cut), or restore it.
export const setPayrollLineAdjustment   = (lineId, kind, data) => api.put(`/hr/payroll/lines/${lineId}/adjustments/${kind}`, data);
export const clearPayrollLineAdjustment = (lineId, kind) => api.delete(`/hr/payroll/lines/${lineId}/adjustments/${kind}`);
export const getPayrollLineAttendanceCuts = (lineId) => api.get(`/hr/payroll/lines/${lineId}/attendance-cuts`);
export const simulateAttendanceCut = (data) => api.post('/hr/payroll/attendance-cut/simulate', data);
export const regeneratePayrollLine = (id, employeeId) => api.post(`/hr/payroll/periods/${id}/regenerate-line/${employeeId}`);
// Re-derives every line's leave/Alpha/half-day/late-early deductions from the current records.
export const refreshPayrollDeductions = (id) => api.post(`/hr/payroll/periods/${id}/refresh-deductions`);
export const reviewAllPayrollLines = (id) => api.post(`/hr/payroll/periods/${id}/review-all`);
export const closePayrollPeriod  = (id) => api.post(`/hr/payroll/periods/${id}/close`);
export const markPayrollPeriodPaid = (id) => api.post(`/hr/payroll/periods/${id}/mark-paid`);
// Ledger posting runs automatically when a period is closed; this only re-runs one
// that failed (after fixing its cause) instead of waiting for the retry sweep.
export const retryPayrollPosting = (id) => api.post(`/hr/payroll/periods/${id}/post-accounting`);
export const deletePayrollPeriod = (id) => api.delete(`/hr/payroll/periods/${id}`);
export const getPayrollBonusEligible = (id, wageComponentId) => api.get(`/hr/payroll/periods/${id}/bonus-eligible`, { params: { wage_component_id: wageComponentId } });
export const applyPayrollBonus = (id, data) => api.post(`/hr/payroll/periods/${id}/apply-bonus`, data);

// ── HR: THR (Tunjangan Hari Raya) ───────────────────────────────────────────
export const getThrRuns      = () => api.get('/hr/thr/runs');
export const createThrRun    = (data) => api.post('/hr/thr/runs', data);
export const getThrRun       = (id) => api.get(`/hr/thr/runs/${id}`);
export const getThrLines     = (id, params) => api.get(`/hr/thr/runs/${id}/lines`, { params });
export const deleteThrRun    = (id) => api.delete(`/hr/thr/runs/${id}`);
export const closeThrRun     = (id) => api.post(`/hr/thr/runs/${id}/close`);
export const markThrRunPaid  = (id) => api.post(`/hr/thr/runs/${id}/mark-paid`);
export const reviewAllThrLines = (id) => api.post(`/hr/thr/runs/${id}/review-all`);
export const regenerateThrLine = (id, employeeId) => api.post(`/hr/thr/runs/${id}/regenerate-line/${employeeId}`);
export const reviewThrLine   = (lineId, data) => api.post(`/hr/thr/lines/${lineId}/review`, data);
export const unreviewThrLine = (lineId) => api.post(`/hr/thr/lines/${lineId}/unreview`);
export const downloadThrPayslip     = (lineId) => api.get(`/hr/thr/lines/${lineId}/payslip`, { responseType: 'blob' });
export const downloadThrRunPayslips = (runId)  => api.get(`/hr/thr/runs/${runId}/payslips`, { responseType: 'blob' });

// ── HR: Slip Gaji (Payslips) + Pengaturan HR ────────────────────────────────
export const downloadPayslip        = (lineId)   => api.get(`/hr/payroll/lines/${lineId}/payslip`, { responseType: 'blob' });
export const downloadPeriodPayslips = (periodId) => api.get(`/hr/payroll/periods/${periodId}/payslips`, { responseType: 'blob' });

export const getHRSettings    = () => api.get('/hr/settings');
export const updateHRSettings = (data) => api.put('/hr/settings', data);
export const uploadHRLogo     = (formData) => api.post('/hr/settings/logo', formData, { headers: { 'Content-Type': 'multipart/form-data' } });

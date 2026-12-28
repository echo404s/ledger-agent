(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const state = { user: null, meta: null, entries: [], pending: null, pendingKind: '', editing: null, reportPeriod: 'this_month' };
  const loginView = $('login-view'), appView = $('app-view'), toast = $('toast');

  async function api(path, options = {}) {
    const opts = { credentials: 'same-origin', ...options };
    if (opts.body !== undefined && typeof opts.body !== 'string') {
      opts.headers = { 'Content-Type': 'application/json', ...(opts.headers || {}) };
      opts.body = JSON.stringify(opts.body);
    }
    const response = await fetch(path, opts);
    let payload;
    try { payload = await response.json(); } catch (_) { throw { code: 99999, message: '服务响应格式错误' }; }
    if (!response.ok && payload.code === undefined) throw { code: 99999, message: '服务暂时不可用' };
    if (payload.code !== 0) throw { code: payload.code, message: payload.message || '请求失败' };
    return payload.data;
  }

  function notice(message) {
    toast.textContent = message; toast.hidden = false;
    clearTimeout(notice.timer); notice.timer = setTimeout(() => { toast.hidden = true; }, 2400);
  }
  function esc(value) {
    return String(value ?? '').replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  }
  function centsText(minor, signed = true) {
    const negative = minor < 0, abs = Math.abs(minor);
    const text = `${Math.floor(abs / 100)}.${String(abs % 100).padStart(2, '0')}`;
    return negative ? `-¥${text}` : signed ? `+¥${text}` : `¥${text}`;
  }
  function plainAmount(minor) {
    const abs = Math.abs(minor); return `${Math.floor(abs / 100)}.${String(abs % 100).padStart(2, '0')}`;
  }
  function localInputTime(date = new Date()) {
    const p = (n) => String(n).padStart(2, '0');
    return `${date.getFullYear()}-${p(date.getMonth() + 1)}-${p(date.getDate())}T${p(date.getHours())}:${p(date.getMinutes())}`;
  }
  function formatTime(value) {
    return new Date(value).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
  }
  function showLogin() {
    state.user = null; appView.hidden = true; loginView.hidden = false; $('login-password').value = '';
  }
  async function showApp() {
    loginView.hidden = true; appView.hidden = false;
    $('current-user').textContent = `已登录：${state.user.username}`;
    await loadAll();
  }

  $('login-form').addEventListener('submit', async (event) => {
    event.preventDefault(); $('login-error').textContent = '';
    try {
      const data = await api('/api/v1/auth/login', { method: 'POST', body: { username: $('login-username').value.trim(), password: $('login-password').value } });
      state.user = data.user; await showApp();
    } catch (err) { $('login-error').textContent = err.message; }
  });
  $('logout-btn').addEventListener('click', async () => {
    try { await api('/api/v1/auth/logout', { method: 'POST' }); } catch (_) {}
    state.meta = null; state.entries = []; showLogin();
  });

  async function loadAll() {
    try {
      const [meta] = await Promise.all([api('/api/v1/meta'), loadReport()]);
      state.meta = meta; fillSelects(); await loadEntries();
    } catch (err) { handleError(err); }
  }
  function fillSelects() {
    const category = $('entry-category'), payment = $('entry-payment');
    const selectedCategory = category.value, selectedPayment = payment.value;
    category.innerHTML = state.meta.categories.map((item) => `<option value="${esc(item.id)}" data-kind="${esc(item.kind)}">${item.kind === 'expense' ? '支出' : '收入'} · ${esc(item.name)}</option>`).join('');
    payment.innerHTML = state.meta.payment_methods.map((item) => `<option value="${esc(item.id)}">${esc(item.name)}${item.default ? '（默认）' : ''}</option>`).join('');
    if (selectedCategory) category.value = selectedCategory;
    const preferredPayment = state.meta.payment_methods.find((p) => p.default)?.id || state.meta.payment_methods[0]?.id;
    payment.value = selectedPayment || preferredPayment || '';
    filterCategories();
  }
  function filterCategories() {
    const type = $('entry-type').value, category = $('entry-category');
    for (const option of category.options) option.hidden = option.dataset.kind !== type;
    if (category.selectedOptions[0]?.dataset.kind !== type) {
      const first = [...category.options].find((option) => option.dataset.kind === type); if (first) category.value = first.value;
    }
  }
  $('entry-type').addEventListener('change', filterCategories);
  $('report-period').addEventListener('change', async () => { state.reportPeriod = $('report-period').value; await loadReport(); });
  $('refresh-btn').addEventListener('click', async () => { await Promise.all([loadEntries(), loadReport()]); notice('已刷新'); });

  function resetForm() {
    state.editing = null; $('entry-form').reset(); $('entry-time').value = localInputTime();
    $('form-title').textContent = '手动记一笔'; $('form-hint').textContent = '输入后先生成草稿，确认后才入账';
    $('entry-submit').textContent = '生成记账草稿'; $('cancel-edit').hidden = true; filterCategories();
    const preferred = state.meta.payment_methods.find((p) => p.default)?.id; if (preferred) $('entry-payment').value = preferred;
  }
  $('cancel-edit').addEventListener('click', resetForm);

  $('entry-form').addEventListener('submit', async (event) => {
    event.preventDefault();
    const occurred = new Date($('entry-time').value);
    if (Number.isNaN(occurred.getTime())) { notice('请选择有效的发生时间'); return; }
    const body = {
      conversation_id: state.meta.conversation_id,
      entry_type: $('entry-type').value,
      amount: $('entry-amount').value.trim(),
      category_id: $('entry-category').value,
      payment_method_id: $('entry-payment').value,
      occurred_at: occurred.toISOString(),
      note: $('entry-note').value.trim()
    };
    try {
      const editing = state.editing;
      const path = editing ? `/api/v1/entries/${editing.id}/correct` : '/api/v1/actions/manual';
      const action = await api(path, { method: 'POST', body });
      showPending(action, editing ? '确认修改' : '确认记账');
    } catch (err) { handleError(err); }
  });

  function showPending(action, title) {
    state.pending = action; state.pendingKind = title; let payload = action.payload;
    if (typeof payload === 'string') { try { payload = JSON.parse(payload); } catch (_) {} }
    $('pending-section').hidden = false; $('pending-title').textContent = title;
    if (action.kind === 'correct_entry') {
      const edit = payload.replacement;
      $('pending-body').innerHTML = edit
        ? `<div class="pending-amount">${edit.entry_type === 'income' ? '收入' : '支出'} ${centsText(edit.amount_minor, false)}</div><div>冲正原流水，并写入更正后的新流水</div><div class="muted">${esc(edit.note || '')}</div>`
        : '<div class="pending-amount">冲正原流水</div><div>确认后原金额将与冲正抵消，原记录继续保留</div>';
    } else {
      $('pending-body').innerHTML = `<div class="pending-amount">${payload.entry_type === 'income' ? '收入' : '支出'} ${centsText(payload.amount_minor, false)}</div><div class="muted">${esc(payload.note || '')}</div>`;
    }
    $('pending-section').scrollIntoView({ behavior: 'smooth', block: 'center' });
  }
  async function actOnPending(method) {
    if (!state.pending) return;
    try {
      await api(`/api/v1/actions/${state.pending.id}/${method}`, { method: 'POST' });
      state.pending = null; $('pending-section').hidden = true; resetForm(); await Promise.all([loadEntries(), loadReport()]);
      notice(method === 'confirm' ? '已确认入账' : '已取消草稿');
    } catch (err) { handleError(err); }
  }
  $('confirm-btn').addEventListener('click', () => actOnPending('confirm'));
  $('cancel-action-btn').addEventListener('click', () => actOnPending('cancel'));

  async function loadEntries() {
    try { state.entries = await api('/api/v1/entries?limit=100'); renderEntries(); } catch (err) { handleError(err); }
  }
  function renderEntries() {
    const host = $('entries');
    if (!state.entries.length) { host.innerHTML = '<p class="empty">还没有流水，先手动记一笔。</p>'; return; }
    const reversed = new Set(state.entries.filter((e) => e.entry_type === 'reversal' && e.reverses_entry_id).map((e) => e.reverses_entry_id));
    const category = Object.fromEntries(state.meta.categories.map((c) => [c.id, c.name]));
    const payment = Object.fromEntries(state.meta.payment_methods.map((p) => [p.id, p.name]));
    host.innerHTML = state.entries.map((entry) => {
      const isReversal = entry.entry_type === 'reversal', wasReversed = reversed.has(entry.id);
      const typeName = isReversal ? '冲正' : entry.entry_type === 'income' ? '收入' : '支出';
      const editable = !isReversal && !wasReversed;
      const actions = editable ? `<div class="ledger-actions"><button class="ghost" data-edit="${esc(entry.id)}">修改</button><button class="danger" data-delete="${esc(entry.id)}">删除</button></div>` : `<span class="badge">${wasReversed ? '已冲正' : '冲正记录'}</span>`;
      return `<article class="ledger-row ${wasReversed ? 'reversed' : ''}"><div class="ledger-main"><div class="ledger-title">${typeName} · ${esc(category[entry.category_id] || '未知分类')} ${wasReversed ? '<span class="badge">已冲正</span>' : ''}</div><div class="ledger-meta">${formatTime(entry.occurred_at)} · ${esc(payment[entry.payment_method_id] || '未知方式')}${entry.note ? ` · ${esc(entry.note)}` : ''}</div></div><div class="ledger-side"><span class="amount ${esc(entry.entry_type)}">${centsText(entry.amount_minor)}</span>${actions}</div></article>`;
    }).join('');
    host.querySelectorAll('[data-edit]').forEach((button) => button.addEventListener('click', () => beginEdit(button.dataset.edit)));
    host.querySelectorAll('[data-delete]').forEach((button) => button.addEventListener('click', () => beginDelete(button.dataset.delete)));
  }
  function beginDelete(entryID) {
    api(`/api/v1/entries/${entryID}/reverse`, { method: 'POST', body: { conversation_id: state.meta.conversation_id } })
      .then((action) => showPending(action, '确认删除')).catch(handleError);
  }
  function beginEdit(entryID) {
    const entry = state.entries.find((e) => e.id === entryID); if (!entry) return;
    state.editing = entry; $('entry-type').value = entry.entry_type; filterCategories(); $('entry-category').value = entry.category_id;
    $('entry-payment').value = entry.payment_method_id; $('entry-amount').value = plainAmount(entry.amount_minor);
    $('entry-note').value = entry.note || ''; $('entry-time').value = localInputTime(new Date(entry.occurred_at));
    $('form-title').textContent = '修改流水'; $('form-hint').textContent = '确认后会冲正原流水并写入新流水'; $('entry-submit').textContent = '生成更正草稿'; $('cancel-edit').hidden = false;
    $('pending-section').hidden = true; state.pending = null; $('entry-form').scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  async function loadReport() {
    if (!state.meta) return;
    try {
      const report = await api(`/api/v1/reports/categories?period=${encodeURIComponent(state.reportPeriod)}`);
      $('report-summary').innerHTML = `<div class="summary-item"><span>收入</span><strong>${centsText(report.income_minor, false)}</strong></div><div class="summary-item"><span>支出</span><strong>${centsText(report.expense_minor, false)}</strong></div><div class="summary-item"><span>净额</span><strong>${centsText(report.net_minor)}</strong></div>`;
      $('report-categories').innerHTML = report.categories.length ? report.categories.map((item) => `<div class="category-row"><span>${esc(item.category_name)} <small class="muted">${item.entry_count} 笔</small></span><strong class="amount ${item.amount_minor >= 0 ? 'income' : 'expense'}">${centsText(item.amount_minor)}</strong></div>`).join('') : '<p class="muted">本周期暂无流水</p>';
    } catch (err) { handleError(err); }
  }

  function handleError(err) {
    if (err && (err.code === 40001 || err.code === 40002)) { showLogin(); if (err.code === 40002) $('login-error').textContent = err.message; return; }
    notice(err?.message || '请求失败');
  }

  async function bootstrap() {
    try { state.user = await api('/api/v1/auth/me'); await showApp(); } catch (_) { showLogin(); }
  }
  bootstrap();
})();

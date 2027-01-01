(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const loginView = $('login-view'), appView = $('app-view'), toast = $('toast');
  const state = {
    user: null, meta: null, entries: [], reportPeriod: 'this_month', editing: null,
    formBusy: false, agentBusy: false, pending: null, pendingBusy: null, pendingUnknown: false,
    pendingMessage: '', pendingError: false, replaceCandidate: null, replaceBusy: false
  };
  const statusLabels = { pending: '待确认', confirmed: '已确认', cancelled: '已取消', expired: '已过期', superseded: '已被替代', unknown: '状态未知' };

  async function api(path, options = {}) {
    const opts = { credentials: 'same-origin', ...options };
    if (opts.body !== undefined && typeof opts.body !== 'string') {
      opts.headers = { 'Content-Type': 'application/json', ...(opts.headers || {}) };
      opts.body = JSON.stringify(opts.body);
    }
    let response;
    try { response = await fetch(path, opts); } catch (_) {
      throw { code: 'NETWORK', network: true, message: '网络异常，请检查连接后重试' };
    }
    let payload;
    try { payload = await response.json(); } catch (_) {
      throw { code: 99999, network: !response.ok, message: '服务响应格式错误或暂时不可用' };
    }
    if (!response.ok && payload.code === undefined) throw { code: 99999, network: true, message: '服务暂时不可用' };
    if (payload.code !== 0) throw { code: payload.code, message: payload.message || '请求失败' };
    return payload.data;
  }

  function notice(message) {
    toast.textContent = message; toast.hidden = false;
    clearTimeout(notice.timer); notice.timer = setTimeout(() => { toast.hidden = true; }, 2600);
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
  function categoryName(id) { return state.meta?.categories.find((item) => item.id === id)?.name || '未知分类'; }
  function paymentName(id) { return state.meta?.payment_methods.find((item) => item.id === id)?.name || '未知方式'; }
  function entryTypeName(type) { return type === 'income' ? '收入' : type === 'reversal' ? '冲正' : '支出'; }
  function parsePayload(action) {
    let payload = action?.payload || {};
    if (typeof payload === 'string') { try { payload = JSON.parse(payload); } catch (_) { payload = {}; } }
    return payload;
  }

  function showLogin() {
    state.user = null; state.meta = null; state.entries = []; state.pending = null; state.replaceCandidate = null;
    appView.hidden = true; loginView.hidden = false; $('login-password').value = '';
    $('pending-section').hidden = true; $('replace-section').hidden = true;
    $('agent-reply').hidden = true; $('agent-fallback').hidden = true; $('agent-text').value = ''; setAgentBusy(false);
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
    showLogin();
  });

  const agentModelCodes = new Set([50001, 50002, 50003, 50004, 50005, 50006]);
  function setAgentBusy(busy) {
    state.agentBusy = busy; const button = $('agent-send-btn'), retry = $('agent-retry-btn');
    if (button) { button.disabled = busy; button.textContent = busy ? '理解中…' : '智能识别'; }
    if (retry) retry.disabled = busy;
  }
  function clearAgentNotices() {
    $('agent-reply').hidden = true; $('agent-reply').textContent = '';
    $('agent-fallback').hidden = true; $('agent-fallback-message').textContent = '';
  }
  $('agent-form').addEventListener('submit', async (event) => { event.preventDefault(); await sendAgentMessage(); });
  $('agent-retry-btn').addEventListener('click', sendAgentMessage);
  $('agent-manual-btn').addEventListener('click', useManualFallback);

  async function sendAgentMessage() {
    if (state.agentBusy) return;
    const text = $('agent-text').value.trim();
    if (!text) { notice('请先用一句话描述要记录的收支'); $('agent-text').focus(); return; }
    clearAgentNotices(); setAgentBusy(true);
    try {
      const result = await api('/api/v1/agent/messages', {
        method: 'POST', body: { conversation_id: state.meta.conversation_id, text }
      });
      const reply = (result.reply || '').trim() || '已处理完成，没有需要确认的草稿。';
      $('agent-reply').textContent = reply; $('agent-reply').hidden = false;
      $('agent-text').value = '';
      await syncPendingAfterAgent(true);
    } catch (err) {
      if (err.code === 40001 || err.code === 40002) { handleError(err); return; }
      if (err.network) {
        showAgentFailure('服务暂时不可用', '无法连接记账服务，请稍后重试。原输入已保留，已有草稿状态以重新连接后的查询结果为准。');
        return;
      }
      if (agentModelCodes.has(err.code)) {
        showAgentFailure('智能理解暂时不可用', `${err.message || '模型暂时不可用'}。原始输入已保留，你可以重试，或直接使用下方手动记账。`);
        await recoverPendingAfterAgentFailure();
        return;
      }
      handleError(err);
    } finally { setAgentBusy(false); }
  }
  function showAgentFailure(title, message) {
    $('agent-reply').hidden = true; $('agent-fallback-title').textContent = title;
    $('agent-fallback-message').textContent = message; $('agent-fallback').hidden = false;
  }
  async function reconcilePendingAfterAgent(message, clearWhenMissing) {
    try {
      const data = await api(`/api/v1/actions/pending?conversation_id=${encodeURIComponent(state.meta.conversation_id)}`);
      if (data.action) showPendingAction(data.action, message);
      else if (clearWhenMissing) clearPendingAction();
    } catch (_) {
      // 查询失败时保留页面当前卡片，不能把内存中的草稿误当成已取消。
    }
  }
  async function syncPendingAfterAgent(success) {
    await reconcilePendingAfterAgent(success ? '智能记账已生成待确认草稿，请确认后入账。' : '', success);
  }
  async function recoverPendingAfterAgentFailure() {
    await reconcilePendingAfterAgent('智能理解未完成，已恢复当前待确认草稿；可继续确认或取消。', false);
  }
  function useManualFallback() {
    const original = $('agent-text').value.trim();
    if (original && !$('entry-note').value.trim()) $('entry-note').value = original.slice(0, 500);
    $('entry-form').scrollIntoView({ behavior: 'smooth', block: 'start' });
    setTimeout(() => $('entry-amount').focus(), 250);
    notice('已切换到手动记账，请填写金额和分类');
  }

  async function loadAll() {
    try {
      state.meta = await api('/api/v1/meta'); fillSelects(); resetForm();
      await Promise.all([loadEntries(), loadReport()]);
      await loadPendingAction(true);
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
  $('refresh-btn').addEventListener('click', async () => {
    await Promise.all([loadEntries(), loadReport()]); await loadPendingAction(true); notice('已刷新');
  });

  function resetForm() {
    state.editing = null; state.formBusy = false; $('entry-form').reset(); $('entry-time').value = localInputTime();
    $('form-title').textContent = '手动记一笔'; $('form-hint').textContent = '输入后先生成草稿，确认后才入账';
    $('entry-submit').textContent = '生成记账草稿'; $('entry-submit').disabled = false; $('cancel-edit').hidden = true;
    filterCategories();
    const preferred = state.meta?.payment_methods.find((p) => p.default)?.id; if (preferred) $('entry-payment').value = preferred;
  }
  $('cancel-edit').addEventListener('click', resetForm);

  function formButtonBusy(busy) {
    state.formBusy = busy; const button = $('entry-submit'); button.disabled = busy;
    if (busy) button.textContent = state.editing ? '生成更正草稿中…' : '生成记账草稿中…';
    else button.textContent = state.editing ? '生成更正草稿' : '生成记账草稿';
  }
  $('entry-form').addEventListener('submit', async (event) => {
    event.preventDefault(); if (state.formBusy) return;
    const occurred = new Date($('entry-time').value);
    if (Number.isNaN(occurred.getTime())) { notice('请选择有效的发生时间'); return; }
    const body = {
      conversation_id: state.meta.conversation_id, entry_type: $('entry-type').value,
      amount: $('entry-amount').value.trim(), category_id: $('entry-category').value,
      payment_method_id: $('entry-payment').value, occurred_at: occurred.toISOString(), note: $('entry-note').value.trim()
    };
    const editing = state.editing;
    const path = editing ? `/api/v1/entries/${editing.id}/correct` : '/api/v1/actions/manual';
    await submitNewAction(path, body, editing ? '更正草稿已生成，请确认后写入。' : '记账草稿已生成，请确认后入账。');
  });

  async function submitNewAction(path, body, successMessage) {
    formButtonBusy(true);
    try {
      const action = await api(path, { method: 'POST', body });
      hideReplacePrompt(); showPendingAction(action, successMessage);
      return action;
    } catch (err) {
      if (err.code === 20005) { await prepareReplacement(path, body); return null; }
      handleError(err); return null;
    } finally { formButtonBusy(false); }
  }

  async function prepareReplacement(path, body) {
    try {
      const data = await api(`/api/v1/actions/pending?conversation_id=${encodeURIComponent(state.meta.conversation_id)}`);
      if (!data.action) { notice('草稿状态已变化，请重新提交。'); await loadPendingAction(false); return; }
      state.pending = data.action; state.pendingBusy = null; state.pendingUnknown = false;
      state.pendingMessage = '当前会话已有一张待确认草稿。'; state.pendingError = false; renderPendingAction();
      state.replaceCandidate = { path, body }; state.replaceBusy = false; renderReplacePrompt(data.action, body);
      $('replace-section').scrollIntoView({ behavior: 'smooth', block: 'center' });
    } catch (err) { handleError(err); }
  }

  function candidateView(body) {
    return {
      title: state.editing ? '本次修改' : '本次新草稿',
      amountText: `${entryTypeName(body.entry_type)} ¥${body.amount}`,
      detail: `${categoryName(body.category_id)} · ${paymentName(body.payment_method_id)} · ${formatTime(body.occurred_at)}${body.note ? ` · ${body.note}` : ''}`
    };
  }
  function renderReplacePrompt(action, body) {
    const oldView = buildActionViewModel(action), nextView = candidateView(body);
    $('replace-body').innerHTML = `<div class="replace-option"><h3>当前待确认草稿</h3><strong>${esc(oldView.amountText)}</strong><span class="muted">${esc(oldView.detailText)}</span></div><div class="replace-option"><h3>${esc(nextView.title)}</h3><strong>${esc(nextView.amountText)}</strong><span class="muted">${esc(nextView.detail)}</span></div>`;
    $('replace-confirm-btn').disabled = false; $('replace-confirm-btn').textContent = '用本次内容替换旧草稿';
    $('replace-section').hidden = false;
  }
  function hideReplacePrompt(clearCandidate = true) {
    $('replace-section').hidden = true; if (clearCandidate) state.replaceCandidate = null;
  }
  $('replace-keep-btn').addEventListener('click', () => { hideReplacePrompt(); notice('已保留旧草稿'); if (state.pending) renderPendingAction(); });
  $('replace-confirm-btn').addEventListener('click', async () => {
    if (state.replaceBusy || !state.replaceCandidate || !state.pending) return;
    state.replaceBusy = true; $('replace-confirm-btn').disabled = true; $('replace-confirm-btn').textContent = '正在替换…';
    const candidate = state.replaceCandidate;
    try {
      const action = await api(candidate.path, { method: 'POST', body: { ...candidate.body, replace_action_id: state.pending.id } });
      state.replaceBusy = false; hideReplacePrompt(); showPendingAction(action, '已替换旧草稿，请确认新内容。');
    } catch (err) {
      state.replaceBusy = false; $('replace-confirm-btn').disabled = false; $('replace-confirm-btn').textContent = '用本次内容替换旧草稿';
      if (err.code === 20006 || err.code === 20005) {
        hideReplacePrompt(); notice(err.message); await syncPendingFromServer('草稿状态已经变化，已重新同步当前待确认内容。');
      } else handleError(err);
    }
  });

  function buildActionViewModel(action) {
    const payload = parsePayload(action);
    if (action.kind === 'correct_entry') {
      const original = state.entries.find((entry) => entry.id === payload.original_entry_id);
      const replacement = payload.replacement;
      const originalText = original
        ? `${entryTypeName(original.entry_type)} ${centsText(original.amount_minor)} · ${categoryName(original.category_id)} · ${formatTime(original.occurred_at)}`
        : `原流水 ${payload.original_entry_id || ''}`;
      if (replacement) {
        return {
          title: '修改流水', status: statusLabels[action.status] || action.status,
          amountText: `${entryTypeName(replacement.entry_type)} ${centsText(replacement.amount_minor, false)}`,
          detailText: `新：${categoryName(replacement.category_id)} · ${paymentName(replacement.payment_method_id)} · ${formatTime(replacement.occurred_at)}${replacement.note ? ` · ${replacement.note}` : ''}`,
          lines: [['原流水', originalText], ['处理方式', '冲正原流水，并写入更正后的新流水']]
        };
      }
      return {
        title: '删除流水', status: statusLabels[action.status] || action.status,
        amountText: original ? `冲正 ${centsText(-original.amount_minor, false)}` : '全额冲正',
        detailText: originalText, lines: [['原流水', originalText], ['处理方式', '确认后冲正，原记录继续保留']]
      };
    }
    return {
      title: action.kind === 'create_entry' ? '新增流水' : '待确认动作', status: statusLabels[action.status] || action.status,
      amountText: `${entryTypeName(payload.entry_type)} ${centsText(payload.amount_minor || 0, false)}`,
      detailText: `${categoryName(payload.category_id)} · ${paymentName(payload.payment_method_id)} · ${payload.occurred_at ? formatTime(payload.occurred_at) : ''}`,
      lines: [['分类与方式', `${categoryName(payload.category_id)} · ${paymentName(payload.payment_method_id)}`], ['发生时间', payload.occurred_at ? formatTime(payload.occurred_at) : '未提供'], ['备注', payload.note || '无']]
    };
  }
  function showPendingAction(action, message) {
    state.pending = action; state.pendingBusy = null; state.pendingUnknown = false; state.pendingMessage = message || ''; state.pendingError = false;
    renderPendingAction(); $('pending-section').scrollIntoView({ behavior: 'smooth', block: 'center' });
  }
  function clearPendingAction() {
    state.pending = null; state.pendingBusy = null; state.pendingUnknown = false; state.pendingMessage = ''; state.pendingError = false;
    $('pending-section').hidden = true;
  }
  function renderPendingAction() {
    const action = state.pending;
    if (!action) { $('pending-section').hidden = true; return; }
    const view = buildActionViewModel(action), pending = action.status === 'pending';
    $('pending-section').hidden = false; $('pending-title').textContent = view.title;
    const pill = $('pending-status'); pill.textContent = state.pendingUnknown ? statusLabels.unknown : view.status; pill.className = `pill ${state.pendingUnknown ? 'expired' : action.status}`;
    const lines = (view.lines || []).map(([label, value]) => `<div class="pending-line"><span>${esc(label)}</span><span>${esc(value)}</span></div>`).join('');
    const expiry = pending ? `<div class="muted">有效至 ${esc(formatTime(action.expires_at))}</div>` : '';
    $('pending-body').innerHTML = `<div class="pending-amount">${esc(view.amountText)}</div>${lines}${expiry}`;
    const message = $('pending-message'); message.textContent = state.pendingMessage || ''; message.className = `pending-message${state.pendingError ? ' error' : ''}`;
    const confirm = $('confirm-btn'), cancel = $('cancel-action-btn'), recheck = $('recheck-btn');
    confirm.hidden = !pending; cancel.hidden = !pending; recheck.hidden = !state.pendingUnknown;
    const busy = Boolean(state.pendingBusy);
    confirm.disabled = busy || state.pendingUnknown || !pending; cancel.disabled = busy || state.pendingUnknown || !pending;
    confirm.textContent = state.pendingBusy === 'confirm' ? '确认中…' : state.pendingBusy === 'recheck' ? '检查中…' : '确认入账';
    cancel.textContent = state.pendingBusy === 'cancel' ? '取消中…' : '取消';
  }

  async function loadPendingAction(showRecoveredNotice) {
    try {
      const data = await api(`/api/v1/actions/pending?conversation_id=${encodeURIComponent(state.meta.conversation_id)}`);
      state.replaceCandidate = null; hideReplacePrompt();
      if (data.action) { showPendingAction(data.action, showRecoveredNotice ? '已恢复上次未处理的草稿。' : ''); }
      else { clearPendingAction(); }
    } catch (err) { handleError(err); }
  }
  async function syncPendingFromServer(message) {
    try {
      const data = await api(`/api/v1/actions/pending?conversation_id=${encodeURIComponent(state.meta.conversation_id)}`);
      if (data.action) showPendingAction(data.action, message || ''); else { clearPendingAction(); notice(message || '当前没有待确认草稿'); }
    } catch (err) { handleError(err); }
  }

  $('confirm-btn').addEventListener('click', confirmPending);
  $('cancel-action-btn').addEventListener('click', cancelPending);
  $('recheck-btn').addEventListener('click', () => { if (state.pending) reconcilePending(state.pending.id, '正在重新检查动作状态…'); });

  async function confirmPending() {
    if (!state.pending || state.pendingBusy || state.pendingUnknown) return;
    const actionID = state.pending.id;
    state.pendingBusy = 'confirm'; state.pendingMessage = '正在确认并入账，请不要关闭页面…'; state.pendingError = false; renderPendingAction();
    try {
      const confirmation = await api(`/api/v1/actions/${actionID}/confirm`, { method: 'POST' });
      await completeConfirmed(confirmation.action || { ...state.pending, status: 'confirmed' }, confirmation);
    } catch (err) {
      if (err.network || [20001, 20002, 20003, 20004, 20006].includes(err.code)) {
        await reconcilePending(actionID, err.network ? '确认请求网络异常，正在核对服务端实际状态…' : err.message);
      } else {
        state.pendingBusy = null; state.pendingMessage = err.message; state.pendingError = true; renderPendingAction();
      }
    }
  }
  async function cancelPending() {
    if (!state.pending || state.pendingBusy || state.pendingUnknown) return;
    const actionID = state.pending.id;
    state.pendingBusy = 'cancel'; state.pendingMessage = '正在取消草稿…'; state.pendingError = false; renderPendingAction();
    try {
      const action = await api(`/api/v1/actions/${actionID}/cancel`, { method: 'POST' });
      completeCancelled(action);
    } catch (err) {
      if (err.network || [20001, 20002, 20003, 20004, 20006].includes(err.code)) {
        await reconcilePending(actionID, err.network ? '取消请求网络异常，正在核对服务端实际状态…' : err.message);
      } else {
        state.pendingBusy = null; state.pendingMessage = err.message; state.pendingError = true; renderPendingAction();
      }
    }
  }
  function confirmedMessage(action, confirmation) {
    if (action.kind === 'create_entry') return '已确认入账，流水和报表已更新。';
    if (confirmation?.replacement) return '已确认修改：原流水已冲正，并写入更正后的新流水。';
    return '已确认删除：原流水已冲正，原记录继续保留。';
  }
  async function completeConfirmed(action, confirmation) {
    const message = confirmedMessage(action, confirmation);
    state.pending = { ...action, status: 'confirmed' }; state.pendingBusy = null; state.pendingUnknown = false; state.pendingMessage = message; state.pendingError = false;
    renderPendingAction(); resetForm(); notice(message);
    try { await Promise.all([loadEntries(), loadReport()]); } catch (_) {}
  }
  function completeCancelled(action) {
    state.pending = { ...action, status: 'cancelled' }; state.pendingBusy = null; state.pendingUnknown = false; state.pendingMessage = '已取消该草稿，没有写入账本。'; state.pendingError = false;
    renderPendingAction(); resetForm(); notice('已取消草稿');
  }
  async function reconcilePending(actionID, progressMessage) {
    state.pendingBusy = 'recheck'; state.pendingMessage = progressMessage; state.pendingError = false; renderPendingAction();
    try {
      const action = await api(`/api/v1/actions/${actionID}`);
      state.pendingBusy = null; state.pendingUnknown = false;
      if (action.status === 'confirmed') { await completeConfirmed(action, null); return; }
      state.pending = action;
      if (action.status === 'pending') { state.pendingMessage = '网络已恢复，草稿仍在等待确认，可重新点击确认或取消。'; state.pendingError = false; renderPendingAction(); return; }
      state.pendingMessage = `动作状态已更新为“${statusLabels[action.status] || action.status}”，当前不能再确认。`; state.pendingError = action.status === 'expired';
      renderPendingAction(); resetForm();
    } catch (err) {
      state.pendingBusy = null; state.pendingUnknown = true; state.pendingMessage = `${progressMessage || '暂时无法确认结果'} 请稍后点击“重新检查状态”。`; state.pendingError = true; renderPendingAction();
    }
  }

  async function loadEntries() {
    try { state.entries = await api('/api/v1/entries?limit=100'); renderEntries(); } catch (err) { handleError(err); }
  }
  function renderEntries() {
    const host = $('entries');
    if (!state.entries.length) { host.innerHTML = '<p class="empty">还没有流水，先手动记一笔。</p>'; return; }
    const reversed = new Set(state.entries.filter((e) => e.entry_type === 'reversal' && e.reverses_entry_id).map((e) => e.reverses_entry_id));
    host.innerHTML = state.entries.map((entry) => {
      const isReversal = entry.entry_type === 'reversal', wasReversed = reversed.has(entry.id);
      const editable = !isReversal && !wasReversed;
      const actions = editable ? `<div class="ledger-actions"><button class="ghost" data-edit="${esc(entry.id)}">修改</button><button class="danger" data-delete="${esc(entry.id)}">删除</button></div>` : `<span class="badge">${wasReversed ? '已冲正' : '冲正记录'}</span>`;
      return `<article class="ledger-row ${wasReversed ? 'reversed' : ''}"><div class="ledger-main"><div class="ledger-title">${entryTypeName(entry.entry_type)} · ${esc(categoryName(entry.category_id))} ${wasReversed ? '<span class="badge">已冲正</span>' : ''}</div><div class="ledger-meta">${formatTime(entry.occurred_at)} · ${esc(paymentName(entry.payment_method_id))}${entry.note ? ` · ${esc(entry.note)}` : ''}</div></div><div class="ledger-side"><span class="amount ${esc(entry.entry_type)}">${centsText(entry.amount_minor)}</span>${actions}</div></article>`;
    }).join('');
    host.querySelectorAll('[data-edit]').forEach((button) => button.addEventListener('click', () => beginEdit(button.dataset.edit)));
    host.querySelectorAll('[data-delete]').forEach((button) => button.addEventListener('click', () => beginDelete(button.dataset.delete)));
  }
  async function beginDelete(entryID) {
    await submitNewAction(`/api/v1/entries/${entryID}/reverse`, { conversation_id: state.meta.conversation_id }, '删除草稿已生成，请确认后冲正。');
  }
  function beginEdit(entryID) {
    const entry = state.entries.find((e) => e.id === entryID); if (!entry) return;
    hideReplacePrompt(); state.editing = entry; $('entry-type').value = entry.entry_type; filterCategories(); $('entry-category').value = entry.category_id;
    $('entry-payment').value = entry.payment_method_id; $('entry-amount').value = plainAmount(entry.amount_minor);
    $('entry-note').value = entry.note || ''; $('entry-time').value = localInputTime(new Date(entry.occurred_at));
    $('form-title').textContent = '修改流水'; $('form-hint').textContent = '确认后会冲正原流水并写入新流水'; $('entry-submit').textContent = '生成更正草稿'; $('cancel-edit').hidden = false;
    $('entry-form').scrollIntoView({ behavior: 'smooth', block: 'start' });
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

/*
 * grafana-gateway: team invites script.
 *
 * Injected into /org/teams/** pages only. Its single job is the team invite
 * flow: when the Add member dialog is given a user that does not exist, offer
 * "Invite user" and create an invite link. It is not a general-purpose hook.
 *
 * The script reads the team uid from location.pathname, anchors on the dialog
 * form name and control labels, and isolates its own modal with Shadow DOM, so
 * Grafana frontend changes do not require changes here (the worst case is that
 * the invite entry falls back to the native add-member flow).
 */
(function () {
  'use strict';
  if (window.__bfeTeamInviteLoaded) {
    return;
  }
  window.__bfeTeamInviteLoaded = true;

  var scriptEl = document.currentScript || (function () {
    var all = document.querySelectorAll('script[data-bfe-team-invites]');
    return all[all.length - 1];
  })();
  var API_BASE = '/__bfe/invite';
  try {
    // The injecting tag carries the gateway prefix; fall back to the script URL
    // so renaming the asset never breaks the API base.
    var declared = scriptEl.getAttribute && scriptEl.getAttribute('data-bfe-api-base');
    if (declared) {
      API_BASE = declared;
    } else if (scriptEl.src) {
      API_BASE = scriptEl.src.replace(/\/static\/[^/]+\.js.*$/, '');
    }
  } catch (e) { /* keep default */ }

  var TEAM_RE = /\/org\/teams\/edit\/([^/?#]+)/;
  var state = { teamUid: null, teamName: '', canInvite: false, loading: false };

  // ---------- 基础工具 ----------
  function api(path, options) {
    var opts = options || {};
    return fetch(API_BASE + path, {
      method: opts.method || 'GET',
      credentials: 'same-origin',
      headers: opts.body ? { 'Content-Type': 'application/json' } : {},
      body: opts.body ? JSON.stringify(opts.body) : undefined,
    }).then(function (resp) {
      return resp.text().then(function (text) {
        var data = {};
        try { data = text ? JSON.parse(text) : {}; } catch (e) { data = { message: text }; }
        return { ok: resp.ok, status: resp.status, data: data };
      });
    });
  }

  function fmtTime(unix) {
    if (!unix) { return '永久有效'; }
    try {
      return new Date(unix * 1000).toLocaleString();
    } catch (e) {
      return '';
    }
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(text);
    }
    return new Promise(function (resolve, reject) {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      try {
        document.execCommand('copy');
        resolve();
      } catch (e) {
        reject(e);
      } finally {
        document.body.removeChild(ta);
      }
    });
  }

  // ---------- 页面骨架 ----------
  var host = document.createElement('div');
  host.id = 'bfe-team-invite-root';
  var shadow = host.attachShadow({ mode: 'open' });
  shadow.innerHTML = [
    '<style>',
    ':host{all:initial}',
    '*{box-sizing:border-box}',
    '.fab{position:fixed;right:20px;bottom:80px;z-index:2147483000;display:none;align-items:center;gap:6px;',
    'padding:9px 15px;border-radius:999px;border:1px solid rgba(255,255,255,.12);cursor:pointer;',
    'font:600 13px/1.2 system-ui,-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;color:#fff;',
    'background:#3b82f6;box-shadow:0 6px 20px rgba(0,0,0,.35)}',
    '.fab:hover{background:#2563eb}',
    '.fab[data-show="1"]{display:inline-flex}',
    '.overlay{position:fixed;inset:0;z-index:2147483001;background:rgba(6,7,10,.62);display:none;',
    'align-items:center;justify-content:center;padding:20px}',
    '.overlay[data-open="1"]{display:flex}',
    '.modal{width:min(600px,100%);max-height:86vh;overflow:auto;border-radius:14px;background:#16181d;',
    'border:1px solid #262a33;color:#e5e7eb;padding:22px;box-shadow:0 24px 64px rgba(0,0,0,.55);',
    'font:13px/1.65 system-ui,-apple-system,"PingFang SC","Microsoft YaHei",sans-serif}',
    '.modal h2{margin:0;font-size:17px;font-weight:600}',
    '.modal h3{margin:20px 0 8px;font-size:13px;font-weight:600;color:#a8b0bd}',
    '.head{display:flex;align-items:flex-start;justify-content:space-between;gap:12px}',
    '.close{background:transparent;border:none;color:#8b93a1;font-size:20px;line-height:1;cursor:pointer;padding:2px 6px}',
    '.close:hover{color:#e5e7eb}',
    '.team{margin:4px 0 16px;color:#a8b0bd}',
    '.form{display:flex;gap:8px}',
    '.form input{flex:1;min-width:0;padding:10px 12px;border-radius:9px;border:1px solid #333a46;',
    'background:#0f1115;color:#e5e7eb;font:inherit}',
    '.form input:focus{outline:none;border-color:#3b82f6}',
    'button.primary{padding:10px 16px;border-radius:9px;border:none;background:#3b82f6;color:#fff;',
    'font:600 13px/1.2 inherit;cursor:pointer}',
    'button.primary:hover{background:#2563eb}',
    'button.primary[disabled]{opacity:.6;cursor:not-allowed}',
    '.result{margin-top:14px;padding:12px;border:1px solid #262a33;background:#111318;border-radius:10px}',
    '.result label{display:block;color:#8b93a1;margin-bottom:6px}',
    '.row{display:flex;gap:8px}',
    '.row input{flex:1;min-width:0;padding:8px 10px;border-radius:8px;border:1px solid #333a46;background:#0f1115;color:#cbd5e1;font:12px/1.4 ui-monospace,Menlo,Consolas,monospace}',
    '.row button,button.ghost{padding:8px 12px;border-radius:8px;border:1px solid #3b4250;background:transparent;',
    'color:#d5dae3;font:600 12px/1.2 inherit;cursor:pointer;white-space:nowrap}',
    '.row button:hover,button.ghost:hover{background:#1e222b}',
    '.hint{margin:8px 0 0;color:#8b93a1;font-size:12px}',
    '.items{display:flex;flex-direction:column;gap:8px}',
    '.item{display:flex;align-items:center;gap:10px;padding:9px 11px;border:1px solid #262a33;border-radius:9px;background:#111318}',
    '.item .who{flex:1;min-width:0}',
    '.item .mail{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}',
    '.item .meta{color:#8b93a1;font-size:12px}',
    '.empty{color:#8b93a1;font-size:12px;padding:6px 0}',
    '.toast{margin-top:12px;font-size:12px;color:#8b93a1;min-height:18px}',
    '.toast[data-kind="err"]{color:#f87171}',
    '.toast[data-kind="ok"]{color:#4ade80}',
    '.banner{position:fixed;left:50%;transform:translateX(-50%);top:14px;z-index:2147482999;display:none;',
    'align-items:center;gap:10px;padding:9px 14px;border-radius:10px;background:#1d2430;color:#dbe3ef;',
    'border:1px solid #2f3a4a;box-shadow:0 10px 28px rgba(0,0,0,.4);font:13px/1.3 system-ui,-apple-system,"PingFang SC",sans-serif}',
    '.banner[data-show="1"]{display:flex}',
    '.banner a{color:#7dd3fc;text-decoration:none;font-weight:600}',
    '.banner a:hover{text-decoration:underline}',
    '.banner .x{background:transparent;border:none;color:#8b93a1;cursor:pointer;font-size:15px;line-height:1}',
    '</style>',
    '<button class="fab" data-show="0" type="button">邀请用户</button>',
    '<div class="overlay" data-open="0">',
    '  <div class="modal" role="dialog" aria-modal="true" aria-label="邀请用户">',
    '    <div class="head"><h2>邀请用户加入团队</h2><button class="close" type="button" aria-label="关闭">×</button></div>',
    '    <p class="team"></p>',
    '    <form class="form"><input class="email" type="text" placeholder="对方邮箱（Grafana 账号邮箱）" autocomplete="off" />',
    '    <button class="primary" type="submit">生成邀请链接</button></form>',
    '    <div class="result" hidden><label>邀请链接（复制后通过 IM / 邮件发给对方）</label>',
    '      <div class="row"><input class="link" readonly /><button class="copy" type="button">复制</button></div>',
    '      <p class="hint">对方用该邮箱账号登录 Grafana 后打开链接，点击“接受邀请”即加入团队。</p></div>',
    '    <h3>待接受的邀请</h3><div class="items"></div>',
    '    <div class="toast"></div>',
    '  </div>',
    '</div>',
    '<div class="banner" data-show="0"><span class="banner-text"></span>',
    '<a class="banner-link" href="#">查看邀请</a><button class="banner-x x" type="button" aria-label="忽略">×</button></div>',
  ].join('\n');
  document.documentElement.appendChild(host);

  var fab = shadow.querySelector('.fab');
  var overlay = shadow.querySelector('.overlay');
  var modal = shadow.querySelector('.modal');
  var teamLine = shadow.querySelector('.team');
  var form = shadow.querySelector('.form');
  var emailInput = shadow.querySelector('.email');
  var primaryBtn = shadow.querySelector('button.primary');
  var resultBox = shadow.querySelector('.result');
  var linkInput = shadow.querySelector('.link');
  var copyBtn = shadow.querySelector('button.copy');
  var itemsBox = shadow.querySelector('.items');
  var toast = shadow.querySelector('.toast');
  var banner = shadow.querySelector('.banner');

  function toastMsg(text, kind) {
    toast.textContent = text || '';
    toast.setAttribute('data-kind', kind || '');
  }

  function setFabVisible(visible) {
    fab.setAttribute('data-show', visible ? '1' : '0');
  }

// ---------- Add member 表单增强：输入的用户不存在时，把“保存”变成“邀请用户” ----------
  // grafana 的 Add member 弹窗是 form[name="addPermission"]（UserPicker 只搜组织内用户）。
  // 用户输入一个不存在的人时它没有候选、保存按钮不可用；这里补一个“邀请用户”入口，生成邀请链接。
  var GF_BASE = API_BASE.replace(/\/__bfe\/invite$/, '');
  var am = { form: null, inviteBtn: null, hint: null, query: '', timer: null, mode: '' };

  function addMemberForm() {
    var forms = document.querySelectorAll('form[name="addPermission"]');
    return forms.length ? forms[forms.length - 1] : null;
  }

  // Add member 弹窗里有多个 combobox（角色 / 用户 / 权限级别），只认“用户”这一个
  function userPickerInput(form) {
    var inputs = form.querySelectorAll('input[role="combobox"]');
    for (var i = 0; i < inputs.length; i++) {
      var label = inputs[i].getAttribute('aria-label') || '';
      if (/用户|user/i.test(label) && !/角色|权限|role|permission/i.test(label)) { return inputs[i]; }
    }
    return form.querySelector('.user-picker input');
  }

  function saveButton(form) {
    return form.querySelector('button[type="submit"]');
  }

  function setHint(text) {
    if (!am.form) { return; }
    if (!am.hint || !am.hint.parentNode) {
      am.hint = document.createElement('div');
      am.hint.id = 'bfe-invite-hint';
      am.hint.style.cssText = 'margin-top:8px;font-size:12px;line-height:1.5;color:#e9a23b';
      am.form.appendChild(am.hint);
    }
    am.hint.textContent = text || '';
    am.hint.style.display = text ? '' : 'none';
  }

  function hideInviteButton() {
    if (am.inviteBtn && am.inviteBtn.parentNode) { am.inviteBtn.parentNode.removeChild(am.inviteBtn); }
    am.inviteBtn = null;
    am.mode = '';
    if (am.form) {
      var save = saveButton(am.form);
      if (save) { save.style.display = ''; }
    }
    setHint('');
  }

  function inviteButtonStyle(busy) {
    return 'margin-left:8px;display:inline-flex;align-items:center;justify-content:center;' +
      'padding:8px 16px;border-radius:8px;border:1px solid transparent;min-height:32px;' +
      'background:' + (busy ? 'rgba(59,130,246,.6)' : '#3b82f6') + ';color:#fff;' +
      'font:600 13px/1 system-ui,-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;' +
      'cursor:' + (busy ? 'wait' : 'pointer') + ';box-shadow:0 1px 2px rgba(0,0,0,.2)';
  }

  // grafana 的 UserPicker 在失焦时会清空“没有选中项”的搜索值，
  // 这里把用户输入的邮箱补回输入框，否则还没点“邀请用户”内容就没了。
  function restorePickerValue() {
    if (am.mode !== 'invite' || !am.query) { return; }
    var form = addMemberForm();
    if (!form) { return; }
    var input = userPickerInput(form);
    if (!input) { return; }
    if ((input.value || '') === am.query) { return; }
    try {
      var setValue = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value').set;
      setValue.call(input, am.query);
    } catch (e) { /* ignore */ }
  }

  function showInviteButton() {
    if (!am.form) { return; }
    var save = saveButton(am.form);
    if (!save) { return; }
    am.mode = 'invite';
    save.style.display = 'none';
    if (!am.inviteBtn) {
      var btn = document.createElement('button');
      btn.type = 'button';
      btn.id = 'bfe-invite-trigger';
      btn.textContent = '邀请用户';
      btn.setAttribute('aria-label', '邀请用户（生成邀请链接）');
      btn.style.cssText = inviteButtonStyle(false);
      am.inviteBtn = btn;
    }
    if (am.inviteBtn.previousElementSibling !== save) {
      save.insertAdjacentElement('afterend', am.inviteBtn);
    }
    setHint('该用户不在现有用户中：点击“邀请用户”生成邀请链接，对方接受后自动加入团队。');
  }

  function showInviteLink(url, email) {
    if (!am.form) { return; }
    var box = document.createElement('div');
    box.style.cssText = 'margin-top:10px;padding:10px 12px;border:1px solid #2f3a4a;border-radius:8px;background:#0f1115;font-size:12px';
    var label = document.createElement('div');
    label.style.cssText = 'margin-bottom:6px;color:#a8b0bd';
    label.textContent = '邀请链接（发给 ' + email + '，对方接受后即成为团队成员）：';
    var row = document.createElement('div');
    row.style.cssText = 'display:flex;gap:8px';
    var input = document.createElement('input');
    input.readOnly = true;
    input.value = url || '';
    input.style.cssText = 'flex:1;min-width:0;padding:6px 8px;border-radius:6px;border:1px solid #333a46;background:#16181d;color:#cbd5e1;font:12px ui-monospace,Menlo,Consolas,monospace';
    var copy = document.createElement('button');
    copy.type = 'button';
    copy.textContent = '复制';
    copy.style.cssText = 'padding:6px 12px;border-radius:6px;border:1px solid #3b4250;background:transparent;color:#d5dae3;cursor:pointer;font-size:12px;white-space:nowrap';
    copy.addEventListener('click', function () {
      copyText(input.value).then(function () { copy.textContent = '已复制'; }, function () { /* ignore */ });
    });
    row.appendChild(input);
    row.appendChild(copy);
    box.appendChild(label);
    box.appendChild(row);
    am.form.appendChild(box);
  }

  function createInviteFromDialog() {
    var query = (am.query || '').trim();
    var m = (location.pathname || '').match(TEAM_RE);
    var teamUid = m ? m[1] : (state.teamUid || '');
    if (!teamUid) {
      setHint('没识别到当前团队，请刷新页面后重试');
      return;
    }
    if (!query) {
      setHint('请先输入对方邮箱');
      return;
    }
    if (query.indexOf('@') < 0) {
      setHint('邀请需要对方邮箱：请输入其 Grafana 账号邮箱后再点“邀请用户”。');
      return;
    }
    var btn = am.inviteBtn;
    if (btn) {
      btn.disabled = true;
      btn.textContent = '生成中…';
      btn.style.cssText = inviteButtonStyle(true);
    }
    api('/api/teams/' + encodeURIComponent(teamUid) + '/invites', {
      method: 'POST',
      body: { email: query },
    }).then(function (res) {
      if (btn) {
        btn.disabled = false;
        btn.textContent = '邀请用户';
        btn.style.cssText = inviteButtonStyle(false);
      }
      if (!res.ok) {
        setHint((res.data && res.data.message) || '生成邀请失败');
        return;
      }
      var inv = res.data.invite || {};
      setHint(res.data.reused ? '该邮箱已有待接受的邀请，直接复用下面的链接。' : '邀请链接已生成。');
      showInviteLink(inv.url || '', query);
    }, function () {
      if (btn) {
        btn.disabled = false;
        btn.textContent = '邀请用户';
        btn.style.cssText = inviteButtonStyle(false);
      }
      setHint('网络异常，请稍后重试');
    });
  }

  function checkUserExists(form, query) {
    am.query = query;
    fetch(GF_BASE + '/api/org/users/lookup?query=' + encodeURIComponent(query) + '&limit=100', {
      credentials: 'same-origin',
    }).then(function (resp) {
      return resp.ok ? resp.json() : null;
    }).then(function (list) {
      if (!Array.isArray(list)) { return; }
      // 有候选就保持 grafana 原生“添加成员”流程；完全找不到时才切到“邀请用户”
      if (list.length === 0) {
        showInviteButton();
      } else if (am.mode === 'invite') {
        hideInviteButton();
      }
    }, function () { /* 查询失败不改变原生行为 */ });
  }

  function onAddMemberInput(ev) {
    var form = addMemberForm();
    if (!form || !ev.target || !form.contains(ev.target)) { return; }
    if (ev.target.tagName !== 'INPUT') { return; }
    var label = ev.target.getAttribute('aria-label') || '';
    if (/角色|权限级别|role|permission/i.test(label)) { return; }
    am.form = form;
    var query = (ev.target.value || '').trim();
    if (am.timer) { clearTimeout(am.timer); }
    if (!query) {
      am.query = '';
      if (am.mode === 'invite') { hideInviteButton(); }
      return;
    }
    am.timer = setTimeout(function () { checkUserExists(form, query); }, 350);
  }

  // 弹窗关闭/React 重渲染后校正状态：invite 模式下保持 Save 隐藏、邀请按钮在位
  function syncDialog() {
    var form = addMemberForm();
    if (!form) {
      if (am.inviteBtn) { hideInviteButton(); }
      am.form = null;
      am.inviteBtn = null;
      am.hint = null;
      am.mode = '';
      am.query = '';
      return;
    }
    if (am.form !== form) {
      am.form = form;
      am.inviteBtn = null;
      am.hint = form.querySelector('#bfe-invite-hint');
      am.mode = '';
      am.query = '';
    }
    if (am.mode === 'invite') {
      var save = saveButton(form);
      if (save && save.style.display !== 'none') { save.style.display = 'none'; }
      if (!am.inviteBtn || !am.inviteBtn.parentNode) {
        am.inviteBtn = null;
        showInviteButton();
      }
    }
  }

  document.addEventListener('input', onAddMemberInput, true);

    // 失焦后把输入补回去（grafana 在 blur 时会清空没有选中项的搜索值）
    document.addEventListener('focusout', function (ev) {
      if (!am.form || !ev.target || !am.form.contains(ev.target)) { return; }
      [0, 120, 400].forEach(function (delay) { setTimeout(restorePickerValue, delay); });
    }, true);

    // 捕获阶段的全局点击监听：React 重渲染替换按钮也不会丢点击
    document.addEventListener('click', function (ev) {
      var target = ev.target;
      if (!target || !target.closest) { return; }
      if (target.closest('#bfe-invite-trigger')) {
        ev.preventDefault();
        ev.stopPropagation();
        createInviteFromDialog();
      }
    }, true);

    document.addEventListener('keydown', function (ev) {
      if (ev.key !== 'Enter' || am.mode !== 'invite') { return; }
      var form = addMemberForm();
      if (form && ev.target && form.contains(ev.target)) {
        ev.preventDefault();
        ev.stopPropagation();
        createInviteFromDialog();
      }
    }, true);

  // SPA 页面异步渲染，弹窗重建后重新校正按钮状态（自身插入节点不再触发死循环）
  var pendingSync = false;
  function scheduleSync() {
    if (pendingSync) { return; }
    pendingSync = true;
    var run = function () {
      pendingSync = false;
      syncDialog();
    };
    if (window.requestAnimationFrame) { window.requestAnimationFrame(run); } else { setTimeout(run, 16); }
  }
  try {
    new MutationObserver(scheduleSync).observe(document.documentElement, { childList: true, subtree: true });
  } catch (e) { /* 老浏览器忽略 */ }
  setInterval(syncDialog, 1000);

  // grafana 是 SPA：路径变化后重新识别团队 uid，邀请入口/弹窗都依赖它
  function syncRoute() {
    var m = (location.pathname || '').match(TEAM_RE);
    var uid = m ? m[1] : null;
    if (!uid && overlay.getAttribute('data-open') === '1') { closeModal(); }
    if (state.teamUid === uid) { return; }
    state.teamUid = uid;
    syncDialog();
    if (uid) { checkMyInvites(); }
  }

  syncRoute();
  setInterval(syncRoute, 500);
  checkMyInvites();
  setInterval(checkMyInvites, 60000);
})();

package gateway

import (
	"html/template"
)

// acceptPage is the invite acceptance page. The gateway renders it itself, so it
// does not depend on any Grafana frontend build output.
var acceptPage = template.Must(template.New("accept").Parse(acceptPageHTML))

// acceptPageHTML is the invite acceptance template. Its visible state is driven
// purely by PageData, which yields four cases:
//   - terminal: the invite is unknown, revoked, expired or already accepted, or
//     its team is gone; the page only shows the message (plus a team link when known);
//   - signup: the invitee has no account yet, so a set-password form creates the
//     account and joins the team in one step;
//   - accept: the invitee is logged in with the invited address, so a button
//     accepts the invite;
//   - login: the invitee must sign in or switch accounts before accepting.
const acceptPageHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<meta name="robots" content="noindex, nofollow" />
<title>{{.Title}}</title>
<style>
  :root { color-scheme: light dark; }
  * { box-sizing: border-box; }
  body {
    margin: 0; min-height: 100vh; display: flex; align-items: center; justify-content: center;
    background: #0b0c10; color: #e5e7eb; padding: 24px;
    font: 14px/1.6 system-ui, -apple-system, "PingFang SC", "Microsoft YaHei", sans-serif;
  }
  .card {
    width: min(520px, 100%); background: #16181d; border: 1px solid #262a33; border-radius: 14px;
    padding: 28px; box-shadow: 0 24px 60px rgba(0, 0, 0, .45);
  }
  .brand { display: flex; align-items: center; gap: 10px; margin-bottom: 18px; color: #9ca3af; font-size: 12px; letter-spacing: .08em; text-transform: uppercase; }
  .dot { width: 8px; height: 8px; border-radius: 50%; background: #f97316; }
  h1 { margin: 0 0 10px; font-size: 20px; line-height: 1.35; }
  p { margin: 0 0 14px; color: #a8b0bd; }
  .meta { margin: 16px 0 22px; padding: 12px 14px; background: #111318; border: 1px solid #262a33; border-radius: 10px; font-size: 13px; }
  .meta div { display: flex; justify-content: space-between; gap: 12px; padding: 3px 0; }
  .meta span:first-child { color: #8b93a1; }
  .actions { display: flex; flex-wrap: wrap; gap: 10px; margin-top: 8px; }
  a.btn, button.btn {
    display: inline-flex; align-items: center; justify-content: center; gap: 6px; padding: 10px 18px;
    border-radius: 9px; border: 1px solid transparent; background: #3b82f6; color: #fff; font-size: 14px;
    font-weight: 600; cursor: pointer; text-decoration: none;
  }
  a.btn:hover, button.btn:hover { background: #2563eb; }
  a.btn.secondary { background: transparent; border-color: #3b4250; color: #d5dae3; }
  a.btn.secondary:hover { background: #1e222b; }
  button.btn[disabled] { opacity: .6; cursor: not-allowed; }
  .field { margin-top: 14px; }
  .field label { display: block; margin-bottom: 6px; color: #cbd5e1; font-size: 13px; }
  .field input {
    width: 100%; padding: 10px 12px; border-radius: 9px; border: 1px solid #333a46;
    background: #0f1115; color: #e5e7eb; font: inherit;
  }
  .field input:focus { outline: none; border-color: #3b82f6; }
  .msg { margin-top: 16px; font-size: 13px; min-height: 20px; }
  .msg.error { color: #f87171; }
  .msg.ok { color: #4ade80; }
</style>
</head>
<body>
<main class="card">
  <div class="brand"><span class="dot"></span> Grafana 团队邀请</div>
  <h1>{{.Title}}</h1>
  <p>{{.Message}}</p>
  {{if .TeamName}}
  <div class="meta">
    <div><span>团队</span><span>{{.TeamName}}</span></div>
    {{if .Email}}<div><span>邀请邮箱</span><span>{{.Email}}</span></div>{{end}}
    {{if .Expires}}<div><span>有效期至</span><span>{{.Expires}}</span></div>{{end}}
    {{if .CurrentLogin}}<div><span>当前账号</span><span>{{.CurrentLogin}}</span></div>{{end}}
  </div>
  {{end}}
  {{if .ShowSignup}}
  <form method="post" action="{{.SignupAction}}">
    <div class="field">
      <label for="name">姓名（团队里显示的名字）</label>
      <input id="name" name="name" type="text" autocomplete="name" />
    </div>
    <div class="field">
      <label for="password">设置密码（至少 8 位）</label>
      <input id="password" name="password" type="password" autocomplete="new-password" required minlength="8" />
    </div>
    <div class="field">
      <label for="confirm">确认密码</label>
      <input id="confirm" name="confirm" type="password" autocomplete="new-password" required minlength="8" />
    </div>
    <div class="actions">
      <button class="btn" type="submit">设置密码并加入团队</button>
      {{if .TeamURL}}<a class="btn secondary" href="{{.TeamURL}}">先看看团队</a>{{end}}
    </div>
    {{if .Error}}<div class="msg error">{{.Error}}</div>{{end}}
  </form>
  {{else}}
  <div class="actions">
    {{if .ShowAccept}}<button class="btn" id="accept">接受邀请，加入团队</button>{{end}}
    {{if .LoginURL}}<a class="btn" href="{{.LoginURL}}">登录后接受邀请</a>{{end}}
    {{if .TeamURL}}<a class="btn secondary" href="{{.TeamURL}}">进入团队页面</a>{{end}}
  </div>
  {{end}}
  <div class="msg" id="msg"></div>
</main>
{{if .ShowAccept}}
<script>
  (function () {
    var btn = document.getElementById('accept');
    var msg = document.getElementById('msg');
    if (!btn) { return; }
    btn.addEventListener('click', function () {
      btn.disabled = true;
      msg.className = 'msg';
      msg.textContent = '正在加入团队…';
      fetch({{.AcceptURL}}, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' } })
        .then(function (r) { return r.json().catch(function () { return {}; }); })
        .then(function (body) {
          if (body && body.ok) {
            msg.className = 'msg ok';
            msg.textContent = '已加入团队「' + (body.teamName || '') + '」，正在跳转…';
            setTimeout(function () { window.location.href = body.redirect; }, 700);
            return;
          }
          msg.className = 'msg error';
          msg.textContent = (body && body.message) || '加入失败，请稍后重试。';
          if (body && body.loginUrl) {
            msg.innerHTML = '';
            var a = document.createElement('a');
            a.className = 'btn';
            a.href = body.loginUrl;
            a.textContent = '去登录';
            msg.appendChild(a);
            return;
          }
          btn.disabled = false;
        })
        .catch(function () {
          msg.className = 'msg error';
          msg.textContent = '网络异常，请稍后重试。';
          btn.disabled = false;
        });
    });
  })();
</script>
{{end}}
</body>
</html>
`

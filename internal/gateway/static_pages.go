package gateway

import (
	"html/template"
	"time"
)

// startingPage is the placeholder served while Grafana is not ready yet: it
// refreshes itself, so users never run into "connection refused".
var startingPage = template.Must(template.New("starting").Funcs(template.FuncMap{
	// startup page shows how many seconds have elapsed
	"seconds": func(d time.Duration) int64 { return int64(d / time.Second) },
}).Parse(startingPageHTML))

// setupPage is the first-run guide that asks the user to change the admin password.
var setupPage = template.Must(template.New("setup").Parse(setupPageHTML))

const sharedStyle = `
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
  .dot { width: 8px; height: 8px; border-radius: 50%; background: #f97316; animation: pulse 1.4s ease-in-out infinite; }
  @keyframes pulse { 0%, 100% { opacity: 1; } 50% { opacity: .35; } }
  h1 { margin: 0 0 10px; font-size: 20px; line-height: 1.35; }
  p { margin: 0 0 12px; color: #a8b0bd; }
  .meta { margin: 14px 0 18px; padding: 12px 14px; background: #111318; border: 1px solid #262a33; border-radius: 10px; font-size: 13px; }
  .meta div { display: flex; justify-content: space-between; gap: 12px; padding: 3px 0; }
  .meta span:first-child { color: #8b93a1; }
  .bar { height: 6px; border-radius: 999px; background: #1f242e; overflow: hidden; margin: 6px 0 0; }
  .bar i { display: block; height: 100%; width: 40%; border-radius: 999px; background: #3b82f6; animation: slide 1.6s ease-in-out infinite; }
  @keyframes slide { 0% { margin-left: -40%; } 100% { margin-left: 100%; } }
  label { display: block; margin: 14px 0 6px; color: #cbd5e1; font-size: 13px; }
  input[type=password] {
    width: 100%; padding: 10px 12px; border-radius: 9px; border: 1px solid #333a46;
    background: #0f1115; color: #e5e7eb; font: inherit;
  }
  input[type=password]:focus { outline: none; border-color: #3b82f6; }
  .actions { display: flex; flex-wrap: wrap; gap: 10px; margin-top: 20px; }
  button, a.btn {
    display: inline-flex; align-items: center; justify-content: center; padding: 10px 18px;
    border-radius: 9px; border: 1px solid transparent; background: #3b82f6; color: #fff;
    font: 600 14px/1.2 inherit; cursor: pointer; text-decoration: none;
  }
  button:hover, a.btn:hover { background: #2563eb; }
  button.secondary { background: transparent; border-color: #3b4250; color: #d5dae3; }
  button.secondary:hover { background: #1e222b; }
  .hint { color: #8b93a1; font-size: 12px; margin-top: 10px; }
  .err { color: #f87171; font-size: 13px; margin-top: 12px; }
  .ok { color: #4ade80; font-size: 13px; margin-top: 12px; }
`

const startingPageHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<meta http-equiv="refresh" content="3" />
<title>Grafana 正在启动</title>
<style>` + sharedStyle + `</style>
</head>
<body>
<main class="card">
  <div class="brand"><span class="dot"></span> grafana-gateway</div>
  <h1>Grafana 正在启动…</h1>
  <p>页面会在就绪后自动刷新。首次启动需要初始化数据库（迁移），通常 1～2 分钟。</p>
  <div class="meta">
    <div><span>已等待</span><span>{{seconds .Waited}} 秒</span></div>
    <div><span>上游</span><span>{{.Upstream}}</span></div>
  </div>
  <div class="bar"><i></i></div>
  <p class="hint">若长时间停留在本页：看容器日志是否出现 <code>logger=migrator</code> 或 <code>grafana 已就绪</code>；也可访问 <code>/__bfe/invite/api/status</code> 查看状态。</p>
</main>
</body>
</html>
`

const setupPageHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<meta name="robots" content="noindex, nofollow" />
<title>设置 Grafana 管理员密码</title>
<style>` + sharedStyle + `</style>
</head>
<body>
<main class="card">
  <div class="brand"><span class="dot"></span> grafana-gateway</div>
  {{if .Done}}
    <h1>管理员密码已更新</h1>
    <p>后续网关会使用新密码调用 Grafana 接口（写团队成员等）。</p>
    <p class="hint">建议同时把 <code>.env</code> 里的 <code>GF_ADMIN_PASSWORD</code> 改成新密码，避免与容器环境变量不一致。</p>
    <div class="actions"><a class="btn" href="{{.Home}}">进入 Grafana</a></div>
  {{else}}
    <h1>首次启动：请修改管理员密码</h1>
    <p>当前管理员账号 <strong>{{.AdminUser}}</strong> 仍在使用初始密码（Grafana 首次启动默认 <code>admin / admin</code>）。为安全起见，请先设置新密码。</p>
    <form method="post" action="{{.Action}}">
      <label for="password">新密码（至少 {{.MinLen}} 位）</label>
      <input id="password" name="password" type="password" autocomplete="new-password" required minlength="{{.MinLen}}" />
      <label for="confirm">确认新密码</label>
      <input id="confirm" name="confirm" type="password" autocomplete="new-password" required minlength="{{.MinLen}}" />
      <div class="actions">
        <button type="submit">保存并继续</button>
      </div>
      {{if .Error}}<div class="err">{{.Error}}</div>{{end}}
    </form>
    <form method="post" action="{{.DismissAction}}">
      <div class="actions"><button class="secondary" type="submit">稍后设置</button></div>
    </form>
    <p class="hint">密码通过 Grafana 官方接口 <code>PUT /api/admin/users/:id/password</code> 修改，网关会保存以便后续调用管理员接口。</p>
  {{end}}
</main>
</body>
</html>
`

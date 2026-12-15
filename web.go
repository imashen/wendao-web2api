package main

import (
	"net/http"
)

func (g *gateway) console(w http.ResponseWriter, r *http.Request) {
	if !loopbackRequest(r) && r.URL.Path != "/" {
		writeError(w, http.StatusForbidden, "console is only available on the local computer", "permission_error", "loopback_only")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(consoleHTML))
}

const consoleHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>WenDao Web2API Console</title>
  <style>
    :root {
      --bg:#08111f; --panel:#101d31; --panel2:#0d1829; --line:#ffffff1a;
      --ink:#f4f7fb; --muted:#9db0c8; --violet:#8b6cff; --blue:#49c5ff;
      --green:#42e6a4; --amber:#ffc55d; --red:#ff758f;
    }
    * { box-sizing:border-box; }
    html { color-scheme:dark; }
    body {
      margin:0; min-height:100vh; color:var(--ink); font-family:"Segoe UI","Microsoft YaHei UI",sans-serif;
      background:
        radial-gradient(900px 520px at 12% -10%,#5635d778 0,transparent 62%),
        radial-gradient(760px 520px at 98% 4%,#087fb44f 0,transparent 58%),
        linear-gradient(145deg,#08111f 0%,#0b1424 55%,#091321 100%);
    }
    body:before {
      content:""; position:fixed; inset:0; pointer-events:none; opacity:.18;
      background-image:linear-gradient(#ffffff0a 1px,transparent 1px),linear-gradient(90deg,#ffffff0a 1px,transparent 1px);
      background-size:42px 42px; mask-image:linear-gradient(to bottom,#000,transparent 78%);
    }
    .shell { position:relative; width:min(1460px,94vw); margin:0 auto; padding:28px 0 42px; }
    nav { display:flex; align-items:center; justify-content:space-between; margin-bottom:28px; }
    .brand { display:flex; align-items:center; gap:13px; font-weight:750; letter-spacing:.2px; }
    .brandmark {
      width:43px; height:43px; border-radius:14px; display:grid; place-items:center; font-weight:900; font-size:19px;
      background:linear-gradient(135deg,#9b7bff,#4ec8ff); color:#07101d; box-shadow:0 12px 32px #6c56ff55;
    }
    .brand small { display:block; color:var(--muted); font-weight:500; margin-top:2px; }
    .navmeta { display:flex; align-items:center; gap:10px; }
    .pill {
      display:inline-flex; align-items:center; gap:8px; padding:8px 13px; border:1px solid var(--line);
      background:#ffffff0b; border-radius:999px; color:#c4d3e7; font-size:13px; backdrop-filter:blur(12px);
    }
    .dot { width:8px; height:8px; border-radius:50%; background:var(--amber); box-shadow:0 0 0 5px #ffc55d1b; }
    body[data-state="ready"] .dot { background:var(--green); box-shadow:0 0 0 5px #42e6a421; }
    .layout { display:grid; grid-template-columns:minmax(0,1.28fr) minmax(380px,.72fr); gap:22px; }
    .hero {
      min-height:530px; padding:42px; border:1px solid var(--line); border-radius:28px; position:relative; overflow:hidden;
      background:linear-gradient(145deg,#16243dde,#0e192ce8); box-shadow:0 30px 90px #0000003d; backdrop-filter:blur(18px);
    }
    .hero:after {
      content:""; width:390px; height:390px; border-radius:50%; position:absolute; right:-120px; bottom:-170px;
      background:radial-gradient(circle,#775cff66,transparent 68%); filter:blur(2px);
    }
    .eyebrow { color:#82d7ff; font-size:12px; font-weight:800; letter-spacing:2.4px; margin-bottom:18px; }
    h1 { margin:0; font-size:clamp(38px,4.2vw,64px); line-height:1.08; letter-spacing:-2px; max-width:740px; }
    .gradient { background:linear-gradient(100deg,#a68dff 0%,#64d7ff 58%,#5cf0bd 100%); -webkit-background-clip:text; background-clip:text; color:transparent; }
    .lead { margin:22px 0 0; max-width:690px; color:#b3c2d7; font-size:18px; line-height:1.75; }
    .statusline { display:flex; align-items:center; gap:12px; margin-top:32px; }
    .state-badge { padding:11px 16px; border-radius:13px; font-weight:750; background:#ffc55d1a; color:#ffd481; border:1px solid #ffc55d42; }
    body[data-state="ready"] .state-badge { background:#42e6a41a; color:#72f3bd; border-color:#42e6a442; }
    .status-message { color:#b9c9dd; }
    .qrbox { display:none; margin-top:26px; align-items:center; gap:22px; padding:20px; border-radius:22px; background:#081321cc; border:1px solid #ffffff1a; max-width:560px; }
    .qrbox.visible { display:flex; }
    .qrbox img { width:190px; height:190px; border-radius:16px; background:#fff; padding:10px; }
    .qrbox h3 { margin:0 0 8px; font-size:20px; }
    .qrbox p { margin:0 0 15px; color:var(--muted); line-height:1.6; }
    .actions { display:flex; gap:9px; flex-wrap:wrap; margin-top:22px; }
    button {
      border:1px solid #ffffff1c; background:#ffffff0d; color:#dbe6f4; padding:10px 14px; border-radius:11px;
      font:650 13px "Segoe UI","Microsoft YaHei UI",sans-serif; cursor:pointer;
    }
    button:hover { background:#ffffff16; }
    button.primary { background:linear-gradient(135deg,#795cff,#487de8); border-color:#8c7bff66; color:white; }
    .right { display:grid; gap:22px; }
    .card { border:1px solid var(--line); border-radius:24px; background:#101d31d9; box-shadow:0 24px 70px #0000002d; backdrop-filter:blur(18px); overflow:hidden; }
    .cardhead { display:flex; justify-content:space-between; align-items:center; padding:21px 22px 15px; border-bottom:1px solid #ffffff12; }
    .cardhead h2 { margin:0; font-size:15px; letter-spacing:.2px; }
    .tiny { color:#7f94ae; font-size:11px; font-weight:700; letter-spacing:1.2px; }
    .rows { padding:7px 22px 14px; }
    .row { display:flex; justify-content:space-between; gap:16px; padding:14px 0; border-bottom:1px solid #ffffff0d; }
    .row:last-child { border-bottom:0; }
    .label { color:#8498b1; font-size:13px; }
    .value { text-align:right; font-size:13px; font-weight:650; color:#dce8f7; overflow-wrap:anywhere; }
    .value.good { color:#64efb5; }
    .endpoint { padding:22px; }
    .endpoint-label { color:#7f94ae; font-size:11px; letter-spacing:1.3px; font-weight:800; margin-bottom:9px; }
    .endpoint code { display:block; color:#85dcff; background:#07111f; border:1px solid #ffffff12; padding:14px; border-radius:12px; font:600 14px Consolas,monospace; }
    .endpoint .sub { color:#8fa5be; margin-top:11px; line-height:1.55; font-size:13px; }
    .steps { display:grid; grid-template-columns:repeat(3,1fr); gap:12px; margin:22px 0 0; }
    .step { padding:16px; border:1px solid var(--line); background:#ffffff08; border-radius:16px; }
    .step b { display:block; margin-bottom:5px; color:#eaf1fa; }
    .step span { color:#8fa2ba; font-size:12px; line-height:1.5; }
    .code { padding:21px 22px 24px; }
    pre { margin:0; white-space:pre-wrap; color:#b8d8ef; font:13px/1.65 Consolas,"Cascadia Code",monospace; }
    .prompt { color:#73ecbd; } .flag { color:#a995ff; } .string { color:#ffd37d; }
    footer { display:flex; justify-content:space-between; color:#71869f; font-size:12px; margin-top:24px; padding:0 4px; }
    @media (max-width:980px) {
      .layout { grid-template-columns:1fr; } .hero { min-height:auto; } .steps { grid-template-columns:1fr; }
      .navmeta .pill:first-child { display:none; }
    }
  </style>
</head>
<body data-state="loading">
  <div class="shell">
    <nav>
      <div class="brand">
        <div class="brandmark">W</div>
        <div>WenDao Web2API<small>Local OpenAI-compatible gateway</small></div>
      </div>
      <div class="navmeta">
        <span class="pill">LOCAL ONLY · 127.0.0.1</span>
        <span class="pill"><i class="dot"></i><span id="navStatus">正在检查登录</span></span>
      </div>
    </nav>

    <section class="layout">
      <div class="hero">
        <div class="eyebrow">PERSONAL AI GATEWAY · GO EDITION</div>
        <h1>闻道能力，一键接入<br><span class="gradient">OpenAI 工作流</span></h1>
        <p class="lead">扫码一次，网关会加密缓存自己的登录态。Cookie 有效时静默启动；只有首次使用、到期或被平台拒绝时，才会重新显示学习通二维码。</p>
        <div class="statusline">
          <span class="state-badge" id="stateBadge">正在检查登录状态</span>
          <span class="status-message" id="statusMessage">请稍候…</span>
        </div>
        <div class="qrbox" id="qrbox">
          <img id="qrImage" alt="学习通扫码登录二维码">
          <div>
            <h3>学习通扫码登录</h3>
            <p>打开手机学习通 App 扫描左侧二维码并确认。二维码失效后会自动刷新。</p>
            <div class="actions">
              <button class="primary" id="refreshButton">刷新二维码</button>
              <button id="reloginButton">切换账号</button>
            </div>
          </div>
        </div>
        <div class="steps">
          <div class="step"><b>01 · 扫码认证</b><span>只使用平台自己的 Passport 流程，不接触密码或验证码。</span></div>
          <div class="step"><b>02 · 加密缓存</b><span>登录凭证由 Windows DPAPI 按当前用户加密保存。</span></div>
          <div class="step"><b>03 · 标准接口</b><span>把流式回答映射成 OpenAI Chat Completions 协议。</span></div>
        </div>
      </div>

      <div class="right">
        <div class="card">
          <div class="cardhead"><h2>Gateway status</h2><span class="tiny">LIVE HEALTH</span></div>
          <div class="rows">
            <div class="row"><span class="label">Authentication</span><span class="value" id="authValue">Checking</span></div>
            <div class="row"><span class="label">Cookie expires</span><span class="value" id="expiryValue">—</span></div>
            <div class="row"><span class="label">Workspace</span><span class="value" id="workspaceValue">—</span></div>
            <div class="row"><span class="label">Credential store</span><span class="value good">Windows DPAPI</span></div>
            <div class="row"><span class="label">Runtime</span><span class="value" id="runtimeValue">Go · single binary</span></div>
          </div>
        </div>

        <div class="card endpoint">
          <div class="endpoint-label">OPENAI BASE URL</div>
          <code id="baseURL">http://127.0.0.1:8787/v1</code>
          <div class="sub">Sub2API 上游：Base URL 填上方地址，模型填 <b>wendao</b>。默认只监听本机回环地址。</div>
        </div>

        <div class="card code">
          <div class="endpoint-label">QUICK CHECK</div>
          <pre><span class="prompt">$</span> curl http://127.0.0.1:8787/v1/chat/completions \
  <span class="flag">-H</span> <span class="string">"Content-Type: application/json"</span> \
  <span class="flag">-d</span> <span class="string">'{"model":"wendao","stream":true,
       "messages":[{"role":"user","content":"你好"}]}'</span></pre>
        </div>
      </div>
    </section>

    <footer><span>WenDao Web2API · unofficial personal interoperability tool</span><span>credentials never leave this computer</span></footer>
  </div>
  <script>
    const qrbox=document.getElementById('qrbox');
    const qrImage=document.getElementById('qrImage');
    let revision=-1;
    function field(id,value){ document.getElementById(id).textContent=value || '—'; }
    function render(data){
      document.body.dataset.state=data.ok?'ready':'login';
      document.getElementById('navStatus').textContent=data.ok?'Gateway ready':(data.phase==='error'?'需要处理':'等待扫码');
      document.getElementById('stateBadge').textContent=data.ok?'网关已就绪':(data.phase==='scanned'?'已扫码，等待确认':'等待学习通扫码');
      field('statusMessage',data.message);
      field('authValue',data.ok?'Authenticated · 已认证':'Pending verification');
      document.getElementById('authValue').className='value '+(data.ok?'good':'');
      if(data.cookie_expires_at){ field('expiryValue',new Date(data.cookie_expires_at*1000).toLocaleDateString('zh-CN')+' 到期'); }
      else { field('expiryValue',data.ok?'Session managed by server':'—'); }
      field('workspaceValue',data.workspace_hint || (data.ok?'自动获取':'登录后获取'));
      if(data.qr_available){
        qrbox.classList.add('visible');
        if(revision!==data.qr_revision){ revision=data.qr_revision; qrImage.src='/auth/qr.png?v='+revision; }
      } else {
        qrbox.classList.remove('visible'); revision=-1; qrImage.removeAttribute('src');
      }
    }
    async function poll(){
      try { const response=await fetch('/auth/status',{cache:'no-store'}); render(await response.json()); }
      catch(error){ document.getElementById('stateBadge').textContent='本地网关暂时不可用'; }
      setTimeout(poll,1500);
    }
    document.getElementById('refreshButton').addEventListener('click',async()=>{ await fetch('/auth/refresh',{method:'POST'}); revision=-1; poll(); });
    document.getElementById('reloginButton').addEventListener('click',async()=>{ await fetch('/auth/relogin',{method:'POST'}); revision=-1; poll(); });
    poll();
  </script>
</body>
</html>`

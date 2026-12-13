const byID = (id) => document.getElementById(id);
const api = '/console/api';
const cards = new Map();
let secret = '', epoch = 0, listVersion = 0, listTimer = 0, vnc = null, vncPending = false;
const status = (text) => { byID('status').textContent = text; };
const vncStatus = (text) => { byID('vnc-status').textContent = text; };

async function request(path, method = 'GET', payload = undefined) {
  const generation = epoch;
  if (!secret) throw new Error('请先登录');
  const opts = {method, credentials:'omit', cache:'no-store', redirect:'error',
    headers:{Authorization:`Bearer ${secret}`}};
  if (payload !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(payload);
  }
  const response = await fetch(api + path, opts);
  if (generation !== epoch) throw new Error('网页连接已断开');
  if (!response.ok) {
    if (response.status === 401) lock('令牌无效或本机服务已重启，请重新登录。');
    throw new Error(`请求失败（${response.status}）`);
  }
  const result = response.status === 204 ? null : await response.json();
  if (generation !== epoch) throw new Error('网页连接已断开');
  return result;
}

function wsURL(path) {
  const loc = new URL(path, location.origin);
  loc.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  return loc.href;
}

function disconnectVNC() {
  const prev = vnc;
  vnc = null;
  if (prev) prev.disconnect();
  byID('vnc-credentials').hidden = true;
  byID('vnc-user').value = '';
  byID('vnc-password').value = '';
  byID('vnc-connect').disabled = false;
  byID('vnc-disconnect').disabled = true;
}

function lock(message = '已断开网页连接；终端会话仍在本机保留。') {
  ++epoch;
  secret = '';
  clearInterval(listTimer);
  vncPending = false;
  disconnectVNC();
  vncStatus('');
  byID('term-add').disabled = false;
  for (const id of cards.keys()) dropCard(id);
  byID('workspace').hidden = true;
  byID('login').hidden = false;
  byID('password').value = '';
  status(message);
}

byID('login').addEventListener('submit', async (event) => {
  event.preventDefault();
  const box = byID('password');
  secret = box.value.trim();
  box.value = '';
  const generation = ++epoch;
  try {
    const modes = await request('/capabilities');
    if (epoch !== generation) return;
    byID('terminal-section').hidden = !modes.terminal;
    byID('desktop').hidden = !modes.vnc;
    byID('workspace').hidden = false;
    byID('login').hidden = true;
    status('已连接本机控制台。');
    if (modes.terminal) {
      await refresh();
      if (epoch === generation) listTimer = setInterval(() => refresh().catch(() => {}), 5000);
    }
  } catch (err) {
    if (generation === epoch) lock(err.message);
  }
});
byID('lock').onclick = () => lock();
window.addEventListener('pagehide', () => lock());

byID('vnc-connect').onclick = async () => {
  const generation = epoch;
  if (vnc || vncPending) return;
  vncPending = true;
  byID('vnc-connect').disabled = true;
  vncStatus('正在连接…');
  try {
    const path = api + '/vnc/ws';
    const [{default:RFB},{ticket}] = await Promise.all([
      import('/console/assets/vnc/rfb.js'), request('/grant','POST',{path}),
    ]);
    if (generation !== epoch) return;
    const view = new RFB(byID('vnc-screen'),wsURL(path),
      {shared:true, wsProtocols:['binary',`webmcp-ticket.${ticket}`]});
    vnc = view;
    view.scaleViewport = true;
    byID('vnc-disconnect').disabled = false;
    view.addEventListener('connect', () => { if (vnc === view) vncStatus('VNC 已连接'); });
    view.addEventListener('credentialsrequired', () => {
      if (vnc === view) byID('vnc-credentials').hidden = false;
    });
    view.addEventListener('disconnect', (event) => {
      if (vnc !== view) return;
      disconnectVNC();
      vncStatus(event.detail.clean ? 'VNC 已断开' : '无法连接：VNC 可能已被另一个查看器占用，或本机 VNC 未运行。');
    });
  } catch (err) {
    if (generation === epoch) { disconnectVNC(); vncStatus(err.message); }
  } finally { if (generation === epoch) vncPending = false; }
};
byID('vnc-disconnect').onclick = () => {disconnectVNC(); vncStatus('VNC 已断开');};
byID('vnc-credentials').onsubmit = (event) => {
  event.preventDefault();
  if (vnc) vnc.sendCredentials({username:byID('vnc-user').value,password:byID('vnc-password').value});
  byID('vnc-credentials').hidden = true;
  byID('vnc-user').value = '';
  byID('vnc-password').value = '';
};

function element(tag, text, klass) {
  const e = document.createElement(tag);
  if (text) e.textContent = text;
  if (klass) e.className = klass;
  return e;
}

function dropCard(id) {
  const card = cards.get(id);
  if (!card) return;
  cards.delete(id);
  card.socket?.close();
  card.resize?.disconnect();
  card.term.dispose();
  card.element.remove();
}

function newCard(session) {
  if (!window.Terminal || !window.FitAddon?.FitAddon) throw new Error('终端显示组件未加载');
  const outer = element('article','', 'terminal-card');
  const header = element('h3',`终端 · ${session.id.slice(0,8)}`);
  const toolbar = element('div','', 'toolbar');
  const reconnect = element('button','重新连接');
  const close = element('button','结束终端');
  const info = element('span','', 'state');
  const host = element('div','', 'terminal-host');
  const term = new window.Terminal({cursorBlink:true, convertEol:false, scrollback:1600, cols:80, rows:24});
  const fit = new window.FitAddon.FitAddon();
  term.loadAddon(fit);
  toolbar.append(reconnect,close,info);
  outer.append(header,toolbar,host);
  byID('terminals').append(outer);
  term.open(host);
  const card = {session,term,fit,info,reconnect,socket:null,writable:false,pending:false,element:outer};
  cards.set(session.id,card);
  term.onData((input) => {
    if (card.writable && card.socket?.readyState === WebSocket.OPEN) {
      const bytes = new TextEncoder().encode(input);
      if (bytes.length>65536 || card.socket.bufferedAmount+bytes.length>65536) {
        updateCard(card,'输入过大或连接积压，请分段粘贴');
        return;
      }
      for (let i=0;i<bytes.length;i+=4096) card.socket.send(bytes.subarray(i,i+4096));
    }
  });
  term.onResize(() => sendSize(card));
  card.resize = new ResizeObserver(() => fit.fit());
  card.resize.observe(host);
  reconnect.onclick = () => attach(card);
  close.onclick = async () => {
    if (!confirm('结束这个终端及其命令进程？')) return;
    try {
      await request('/terminal/sessions/'+session.id,'DELETE');
      if (cards.get(session.id) === card) {
        ++listVersion;
        dropCard(session.id);
      }
    }
    catch(err) {if (cards.get(session.id) === card) status(err.message);}
  };
  updateCard(card,'准备连接');
  attach(card);
  return card;
}
function updateCard(card,text) {
  if(text) card.note=text;
  card.info.textContent = `${card.note || ''} · ${card.session.clients} 个连接${card.session.exited ? " · 已退出" : ""}`;
}
function sendSize(card) {
  if (card.writable && card.socket?.readyState===WebSocket.OPEN) {
    card.socket.send(JSON.stringify({type:'resize',cols:card.term.cols,rows:card.term.rows}));
  }
}
async function attach(card) {
  if (card.pending || card.socket?.readyState === WebSocket.OPEN || card.socket?.readyState === WebSocket.CONNECTING) return;
  card.pending = true;
  card.reconnect.disabled = true;
  const generation = epoch;
  try {
    const path=api+'/terminal/sessions/'+card.session.id+'/ws';
    const {ticket}=await request('/grant','POST',{path});
    if (generation !== epoch || cards.get(card.session.id) !== card) return;
    card.term.reset();
    const ws=new WebSocket(wsURL(path),['webmcp-terminal',`webmcp-ticket.${ticket}`]);
    ws.binaryType='arraybuffer';
    card.socket=ws;
    updateCard(card,'正在连接');
    const current=()=>card.socket===ws && cards.get(card.session.id)===card;
    ws.onmessage=(event)=>{
      if (!current()) return;
      if (typeof event.data==='string') {
        try {
          const payload=JSON.parse(event.data);
          if(payload.type==='exit'){
            card.writable=false;
            card.session.exited=true;
            updateCard(card,'会话回放');
          } else if(payload.type==='role'){
            card.writable=payload.writable===true;
            updateCard(card,card.writable?'可输入':'只读 · 另一连接正控制');
            card.fit.fit();
            sendSize(card);
          }
        } catch {}
      } else {
        card.term.write(new Uint8Array(event.data));
      }
    };
    ws.onerror=()=>{if(current()) updateCard(card,'终端连接失败');};
    ws.onclose=()=>{
      if (!current()) return;
      card.writable=false;
      card.reconnect.disabled=false;
      updateCard(card,'已断开 · 可重新连接');
    };
  } catch (err) {
    if(generation===epoch) updateCard(card,err.message);
    card.reconnect.disabled=false;
  } finally {card.pending=false;}
}
async function refresh() {
  const version=++listVersion, generation=epoch;
  const {sessions}=await request('/terminal/sessions');
  if (generation!==epoch || version!==listVersion) return;
  const ids=new Set();
  for(const session of sessions){
    if(!/^[A-Za-z0-9_-]{1,96}$/.test(session.id)) continue;
    ids.add(session.id);
    const card=cards.get(session.id)||newCard(session);
    card.session=session;
    updateCard(card);
  }
  for(const id of cards.keys()) if(!ids.has(id)) dropCard(id);
}
byID('term-refresh').onclick=()=>refresh().catch(err=>status(err.message));
byID('term-add').onclick=async()=>{
  const generation=epoch, button=byID('term-add');
  button.disabled=true;
  try {await request('/terminal/sessions','POST');if(generation===epoch) await refresh();}
  catch(err){if(generation===epoch) status(err.message);}
  finally{if(generation===epoch) button.disabled=false;}
};

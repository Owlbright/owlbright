package main

// mobileHTML is the phone page served over Tailscale. It is self-contained:
// no outside scripts, fonts or images.
const mobileHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="apple-mobile-web-app-capable" content="yes">
<meta name="apple-mobile-web-app-title" content="Owlbright">
<meta name="theme-color" content="#f6f7f9" media="(prefers-color-scheme: light)">
<meta name="theme-color" content="#17181c" media="(prefers-color-scheme: dark)">
<title>Owlbright</title>
<style>
:root{--bg:#f6f7f9;--card:#fff;--text:#1d1b26;--muted:#5f6270;--border:#dcdfe5;--accent:#5a4ba6;--user:#eceaf5;--danger:#b3261e;--code:#f1f2f5}
@media (prefers-color-scheme:dark){:root{--bg:#17181c;--card:#24252c;--text:#ecebf2;--muted:#9da0ab;--border:#363842;--accent:#6d5dcc;--user:#2a2838;--code:#1d1e23}}
*{box-sizing:border-box}html,body{margin:0;height:100%;background:var(--bg);color:var(--text);font:16px/1.5 -apple-system,system-ui,sans-serif}
button,input,textarea,select{font:inherit;color:inherit}
.app{display:flex;flex-direction:column;height:100dvh}
header{display:flex;align-items:center;gap:8px;padding:calc(env(safe-area-inset-top) + 8px) 12px 8px;border-bottom:1px solid var(--border);background:var(--bg)}
header h1{font-size:17px;margin:0;flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.icon{border:none;background:transparent;padding:6px 8px;border-radius:8px;font-size:18px;color:var(--muted)}
main{flex:1;overflow-y:auto;-webkit-overflow-scrolling:touch;padding:12px}
.list a{display:block;padding:12px;border-radius:10px;text-decoration:none;color:var(--text);border-bottom:1px solid var(--border)}
.list small{color:var(--muted)}
.msg{margin:10px 0;max-width:100%}
.msg.user{margin-left:auto;background:var(--user);padding:9px 13px;border-radius:16px;width:fit-content;max-width:85%;white-space:pre-wrap;word-wrap:break-word}
.msg.assistant{word-wrap:break-word}
.msg.assistant p{margin:.4em 0}
.msg pre{background:var(--code);padding:10px;border-radius:8px;overflow-x:auto;font-size:13px}
.msg code{font-family:ui-monospace,Menlo,monospace;font-size:.9em}
.meta{font-size:12px;color:var(--muted)}
.err{color:var(--danger);font-size:14px}
.status{color:var(--muted);font-size:14px;font-style:italic}
footer{padding:8px 10px calc(env(safe-area-inset-bottom) + 8px);border-top:1px solid var(--border);background:var(--bg)}
.row{display:flex;gap:8px;align-items:flex-end}
textarea{flex:1;resize:none;border:1px solid var(--border);border-radius:18px;padding:9px 14px;background:var(--card);max-height:140px;outline:none}
.send{border:none;background:var(--accent);color:#fff;border-radius:50%;width:38px;height:38px;font-size:18px;flex:none}
.send:disabled{opacity:.4}
select{border:1px solid var(--border);background:var(--card);border-radius:8px;padding:4px 6px;font-size:13px;max-width:60vw}
.center{max-width:360px;margin:12vh auto 0;text-align:center;padding:0 16px}
.center input{width:100%;text-align:center;font-size:28px;letter-spacing:8px;padding:10px;border:1px solid var(--border);border-radius:12px;background:var(--card);margin:12px 0}
.center input.name{font-size:16px;letter-spacing:0}
.btn{border:none;background:var(--accent);color:#fff;border-radius:10px;padding:10px 18px;width:100%}
.hidden{display:none!important}
.pilot-log{font-size:14px;color:var(--muted);margin-top:12px}
.pilot-log div{padding:3px 0;border-bottom:1px solid var(--border)}
.ask{background:var(--card);border:1px solid var(--border);border-radius:14px;padding:12px;margin-top:12px}
.ask b{display:block;margin-bottom:10px}
.btns{display:flex;gap:8px;flex-wrap:wrap}
.btn2{border:1px solid var(--border);background:var(--card);border-radius:10px;padding:10px 14px}
</style>
</head>
<body>
<div class="app">
  <header>
    <button class="icon hidden" id="back" aria-label="Chats">‹</button>
    <h1 id="title">Owlbright</h1>
    <select id="model" class="hidden" aria-label="Model"></select>
    <button class="icon hidden" id="new" aria-label="New chat">＋</button>
  </header>
  <main id="main"></main>
  <footer id="composer" class="hidden">
    <div class="row">
      <textarea id="input" rows="1" placeholder="Message"></textarea>
      <button class="send" id="sendBtn" aria-label="Send">↑</button>
    </div>
  </footer>
</div>
<script>
(function(){
var $=function(id){return document.getElementById(id)};
var state={view:'list',chat:null,endpoints:[],busy:false,ctrl:null,pilot:false,timer:null};
function api(path,opts){opts=opts||{};opts.headers=Object.assign({'X-Owlbright':'1','Content-Type':'application/json'},opts.headers||{});opts.credentials='same-origin';return fetch(path,opts)}
function esc(s){return String(s).replace(/[&<>"']/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]})}
function md(src){
  var parts=String(src||'').split(/` + "```" + `/),out='';
  for(var i=0;i<parts.length;i++){
    if(i%2){var body=parts[i].replace(/^[\w+-]*\n/,'');out+='<pre><code>'+esc(body)+'</code></pre>';continue}
    var t=esc(parts[i]).replace(/` + "`" + `([^` + "`" + `]+)` + "`" + `/g,'<code>$1</code>').replace(/\*\*([^*]+)\*\*/g,'<b>$1</b>');
    out+=t.split(/\n{2,}/).map(function(p){return p.trim()?'<p>'+p.replace(/\n/g,'<br>')+'</p>':''}).join('');
  }
  return out;
}
function showPair(){
  $('composer').classList.add('hidden');['back','new','model'].forEach(function(i){$(i).classList.add('hidden')});
  $('title').textContent='Owlbright';
  $('main').innerHTML='<div class="center"><h2>Pair this phone</h2><p class="meta">On your Mac, open Owlbright → Settings → Phone and click “Pair a phone”. Type the code shown there.</p>'+
   '<input id="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" placeholder="000000">'+
   '<input id="dname" class="name" placeholder="Name for this phone" value="iPhone">'+
   '<button class="btn" id="pairBtn">Pair</button><p class="err" id="pairErr"></p></div>';
  $('pairBtn').onclick=function(){
    api('/api/pair',{method:'POST',body:JSON.stringify({code:$('code').value,name:$('dname').value})}).then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j}})}).then(function(x){
      if(x.ok)boot();else $('pairErr').textContent=x.j.error||'Pairing failed';
    });
  };
}
function boot(){
  api('/api/state').then(function(r){
    if(r.status===401){showPair();return null}
    return r.json();
  }).then(function(s){
    if(!s)return;
    state.endpoints=s.endpoints;state.pilot=!!s.pilot;
    var sel=$('model');sel.innerHTML='';
    s.endpoints.forEach(function(e){var o=document.createElement('option');o.value=e.ID;o.textContent=e.Name;if(e.ID===s.activeEndpoint)o.selected=true;sel.appendChild(o)});
    showList();
  }).catch(function(){$('main').innerHTML='<p class="err">Can\'t reach your Mac. Is Owlbright open and Tailscale connected?</p>'});
}
function showList(){
  state.view='list';state.chat=null;if(state.timer){clearInterval(state.timer);state.timer=null}
  $('back').classList.add('hidden');$('new').classList.remove('hidden');$('model').classList.add('hidden');$('composer').classList.add('hidden');
  $('title').textContent='Chats';
  api('/api/chats').then(function(r){return r.json()}).then(function(list){
    var h='<div class="list">'+(state.pilot?'<a href="#" id="pilotTop"><b>Pilot</b><br><small>Give your Mac a task</small></a>':'')+'<a href="#" id="newTop"><b>New chat</b></a>';
    (list||[]).forEach(function(c){h+='<a href="#" data-id="'+esc(c.id)+'">'+esc(c.title||'Untitled')+'<br><small>'+new Date(c.updatedAt).toLocaleString()+'</small></a>'});
    $('main').innerHTML=h+'</div>';
    $('newTop').onclick=function(e){e.preventDefault();openChat(null)};
    if($('pilotTop'))$('pilotTop').onclick=function(e){e.preventDefault();showPilot()};
    Array.prototype.forEach.call(document.querySelectorAll('.list a[data-id]'),function(a){a.onclick=function(e){e.preventDefault();openChat(a.getAttribute('data-id'))}});
  });
}
function render(msgs){
  var h='';msgs.forEach(function(m){
    if(m.role==='user')h+='<div class="msg user">'+esc(m.content)+'</div>';
    else h+='<div class="msg assistant">'+md(m.content)+(m.error?'<div class="err">'+esc(m.error)+'</div>':'')+(m.model?'<div class="meta">'+esc(m.model)+'</div>':'')+'</div>';
  });
  $('main').innerHTML=h;$('main').scrollTop=$('main').scrollHeight;
}
function openChat(id){
  state.view='chat';state.chat=id?{id:id,messages:[]}:{id:null,messages:[]};
  $('back').classList.remove('hidden');$('new').classList.add('hidden');$('model').classList.remove('hidden');$('composer').classList.remove('hidden');
  $('title').textContent=id?'…':'New chat';
  if(!id){render([]);$('input').focus();return}
  api('/api/chat?id='+encodeURIComponent(id)).then(function(r){return r.json()}).then(function(c){state.chat.messages=c.messages||[];$('title').textContent=c.title;render(state.chat.messages)});
}
function send(){
  var text=$('input').value.trim();if(!text||state.busy)return;
  $('input').value='';grow();
  var msgs=state.chat.messages;msgs.push({role:'user',content:text});var reply={role:'assistant',content:''};msgs.push(reply);
  render(msgs);state.busy=true;$('sendBtn').textContent='■';
  var statusEl=document.createElement('div');statusEl.className='status';statusEl.textContent='Thinking…';$('main').appendChild(statusEl);
  state.ctrl=new AbortController();
  api('/api/send',{method:'POST',signal:state.ctrl.signal,body:JSON.stringify({chatId:state.chat.id,text:text,endpointId:$('model').value})}).then(function(r){
    if(!r.ok)return r.json().then(function(j){throw new Error(j.error||r.statusText)});
    var reader=r.body.getReader(),dec=new TextDecoder(),buf='';
    function pump(){return reader.read().then(function(x){
      if(x.done)return;buf+=dec.decode(x.value,{stream:true});var idx;
      while((idx=buf.indexOf('\n\n'))>=0){var line=buf.slice(0,idx);buf=buf.slice(idx+2);if(line.indexOf('data: ')!==0)continue;var ev=JSON.parse(line.slice(6));
        if(ev.type==='chat'){state.chat.id=ev.id;if(!msgs.length||msgs.length<=2)$('title').textContent=ev.title}
        else if(ev.type==='status'){statusEl.textContent=ev.text||''}
        else if(ev.type==='delta'){reply.content+=ev.text;var last=$('main').querySelector('.msg.assistant:last-of-type');if(last)last.innerHTML=md(reply.content);$('main').scrollTop=$('main').scrollHeight}
        else if(ev.type==='done'){if(ev.error)reply.error=ev.error}}
      return pump()})}
    return pump();
  }).catch(function(e){if(e.name!=='AbortError')reply.error=e.message}).then(function(){state.busy=false;state.ctrl=null;$('sendBtn').textContent='↑';render(msgs)});
}
function showPilot(){
  state.view='pilot';
  $('back').classList.remove('hidden');$('new').classList.add('hidden');$('model').classList.add('hidden');$('composer').classList.add('hidden');
  $('title').textContent='Pilot';
  $('main').innerHTML='<div class="row"><textarea id="ptask" rows="2" placeholder="What should your Mac do?"></textarea><button class="send" id="prun" aria-label="Run">↑</button></div><div id="pstate"></div>';
  $('prun').onclick=function(){var t=$('ptask').value.trim();if(!t)return;pilotCall({action:'run',text:t});$('ptask').value=''};
  pilotCall(null);state.timer=setInterval(function(){pilotCall(null)},1500);
}
function pilotCall(body){
  api('/api/pilot',body?{method:'POST',body:JSON.stringify(body)}:{}).then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j}})}).then(function(x){
    if(state.view!=='pilot')return;var el=$('pstate');if(!el)return;
    if(!x.ok){el.innerHTML='<p class="err">'+esc(x.j.error||'Pilot is unavailable')+'</p>';return}
    var s=x.j,h='';
    if(s.running)h+='<p><b>Working:</b> '+esc(s.task)+'</p><div class="btns"><button class="btn2" data-a="stop">Stop</button></div>';
    if(s.waiting==='approve')h+='<div class="ask"><b>'+esc(s.prompt)+'</b><div class="btns"><button class="btn" style="width:auto" data-a="answer" data-t="allow">Allow</button>'+(s.app?'<button class="btn2" data-a="answer" data-t="allow_app">Allow in '+esc(s.app)+'</button>':'')+'<button class="btn2" data-a="answer" data-t="skip">Skip</button><button class="btn2" data-a="answer" data-t="stop">Stop</button></div></div>';
    if(s.waiting==='question')h+='<div class="ask"><b>'+esc(s.prompt)+'</b><div class="row"><textarea id="pans" rows="1" placeholder="Your answer"></textarea><button class="send" id="pansb">↑</button></div></div>';
    h+='<div class="pilot-log">'+(s.log||[]).slice().reverse().map(function(e){return '<div>'+esc(e.text)+'</div>'}).join('')+'</div>';
    var keep=document.activeElement&&document.activeElement.id==='pans'?$('pans').value:null;
    el.innerHTML=h;
    if(keep!==null&&$('pans')){$('pans').value=keep;$('pans').focus()}
    Array.prototype.forEach.call(el.querySelectorAll('button[data-a]'),function(b){b.onclick=function(){pilotCall({action:b.getAttribute('data-a'),text:b.getAttribute('data-t')||''})}});
    if($('pansb'))$('pansb').onclick=function(){var t=$('pans').value.trim();if(t)pilotCall({action:'answer',text:t})};
  }).catch(function(){});
}
function grow(){var t=$('input');t.style.height='auto';t.style.height=Math.min(t.scrollHeight,140)+'px'}
$('input').addEventListener('input',grow);
$('sendBtn').onclick=function(){if(state.busy&&state.ctrl){state.ctrl.abort();return}send()};
$('back').onclick=showList;$('new').onclick=function(){openChat(null)};
boot();
})();
</script>
</body>
</html>`

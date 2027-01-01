package main

// mobileHTML is the phone page served over Tailscale. It is self-contained:
// no outside scripts, fonts or images.
const mobileHTML = `<!doctype html>
<html lang="{{LANG}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="apple-mobile-web-app-capable" content="yes">
<meta name="apple-mobile-web-app-title" content="Owlbright">
<meta name="theme-color" content="#f6f7f9" media="(prefers-color-scheme: light)">
<meta name="theme-color" content="#17181c" media="(prefers-color-scheme: dark)">
<title>Owlbright</title>
<link rel="manifest" href="/manifest.webmanifest">
<link rel="apple-touch-icon" href="/icon-180.png">
<link rel="icon" href="/icon-180.png">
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
.mic{border:1px solid var(--border);background:var(--card);color:var(--text);border-radius:50%;width:38px;height:38px;font-size:17px;flex:none}
.mic.rec{background:var(--danger);border-color:var(--danger);color:#fff}
.mic.busy{opacity:.5}
.set{max-width:480px;margin:0 auto}
.set section{background:var(--card);border:1px solid var(--border);border-radius:14px;padding:14px;margin:12px 0}
.set h3{margin:0 0 6px;font-size:16px}
.set p{margin:6px 0;color:var(--muted);font-size:14px}
.set .btns{margin-top:10px}
.set label{display:flex;gap:10px;align-items:center}
.code-form{display:flex;flex-direction:column;gap:8px;margin-bottom:14px}
.code-form select{max-width:100%;font-size:15px;padding:8px}
.code-log{font-size:14px}
.code-log .u{margin:8px 0 8px auto;background:var(--user);padding:8px 12px;border-radius:14px;width:fit-content;max-width:85%;white-space:pre-wrap}
.code-log .t{margin:6px 0;white-space:pre-wrap;word-wrap:break-word}
.code-log .k{color:var(--muted);font:12px ui-monospace,Menlo,monospace;border-left:2px solid var(--border);padding-left:8px;margin:3px 0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.code-log .a{color:var(--muted);font-size:13px;margin:3px 0}
.code-log .e{color:var(--danger);font-size:13px;margin:3px 0;white-space:pre-wrap}
.code-log .d{color:#2f8f5b;font-size:12px;text-transform:uppercase;letter-spacing:.04em;margin-top:6px}
.ask pre{background:var(--code);border-radius:8px;padding:8px;font-size:12px;white-space:pre-wrap;word-break:break-word;max-height:40vh;overflow:auto;margin:0 0 10px}
.wait,.list small.wait{color:#b26a00}
</style>
</head>
<body>
<div class="app">
  <header>
    <button class="icon hidden" id="back" aria-label="{{Chats}}">‹</button>
    <h1 id="title">Owlbright</h1>
    <select id="model" class="hidden" aria-label="{{Model}}"></select>
    <button class="icon hidden" id="new" aria-label="{{New chat}}">＋</button>
    <button class="icon hidden" id="gear" aria-label="{{This phone}}">⚙︎</button>
  </header>
  <main id="main"></main>
  <footer id="composer" class="hidden">
    <div class="row">
      <textarea id="input" rows="1" placeholder="{{Message}}"></textarea>
      <button class="mic hidden" id="micBtn" aria-label="{{Speak}}">🎙</button>
      <button class="send" id="sendBtn" aria-label="{{Send}}">↑</button>
    </div>
  </footer>
</div>
<script>
(function(){
var $=function(id){return document.getElementById(id)};
var T={{DICT}};
// L translates page text into the language picked in Owlbright; {name} fills in a value.
function L(s,v){var r=T[s]||s;if(v)for(var k in v)r=r.split('{'+k+'}').join(v[k]);return r}
var state={view:'list',chat:null,endpoints:[],busy:false,ctrl:null,pilot:false,timer:null,voice:false,pilotVoice:false,spokeAt:0,asked:''};
// Pairing link from the QR code on the Mac (#pair=123456) and the Pilot
// link from a notification (#pilot). The code is never sent in a URL to the
// server: it stays in the fragment and is posted.
var hash=location.hash||'',qrCode='',openPilot=false;
var hm=hash.match(/pair=(\d{6})/);if(hm)qrCode=hm[1];
if(hash.indexOf('pilot')>=0)openPilot=true;
var cm=hash.match(/code(?:=([0-9a-f]+))?/),openCode=cm?(cm[1]||''):null;
if(hash)history.replaceState(null,'',location.pathname);
var canMic=!!(window.isSecureContext&&navigator.mediaDevices&&navigator.mediaDevices.getUserMedia);
if('serviceWorker' in navigator&&window.isSecureContext){navigator.serviceWorker.register('/sw.js').catch(function(){})}
function phoneName(){var u=navigator.userAgent;return /iPad/.test(u)?'iPad':/iPhone/.test(u)?'iPhone':/Android/.test(u)?L('Android phone'):L('Phone')}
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
  $('main').innerHTML='<div class="center"><h2>'+L('Pair this phone')+'</h2><p class="meta">'+L('On your Mac, open Owlbright → Settings → Phone and click “Pair a phone”. Type the code shown there, or scan the QR code.')+'</p>'+
   '<input id="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" placeholder="000000">'+
   '<input id="dname" class="name" placeholder="'+esc(L('Name for this phone'))+'" value="'+esc(phoneName())+'">'+
   '<button class="btn" id="pairBtn">'+L('Pair')+'</button><p class="err" id="pairErr"></p></div>';
  $('pairBtn').onclick=function(){
    api('/api/pair',{method:'POST',body:JSON.stringify({code:$('code').value,name:$('dname').value})}).then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j}})}).then(function(x){
      if(x.ok)boot();else $('pairErr').textContent=L(x.j.error||'Pairing failed');
    });
  };
  if(qrCode){$('code').value=qrCode;qrCode='';$('pairBtn').onclick()}
}
function boot(){
  api('/api/state').then(function(r){
    if(r.status===401){showPair();return null}
    return r.json();
  }).then(function(s){
    if(!s)return;
    state.endpoints=s.endpoints;state.pilot=!!s.pilot;state.coding=!!s.coding;
    var sel=$('model');sel.innerHTML='';
    s.endpoints.forEach(function(e){var o=document.createElement('option');o.value=e.ID;o.textContent=e.Name;if(e.ID===s.activeEndpoint)o.selected=true;sel.appendChild(o)});
    if(openPilot&&state.pilot){openPilot=false;showPilot()}else if(openCode!==null&&state.coding){var oc=openCode;openCode=null;if(oc)showCodeSession(oc);else showCode()}else showList();
  }).catch(function(){$('main').innerHTML='<p class="err">'+esc(L("Can't reach your Mac. Is Owlbright open and Tailscale connected?"))+'</p>'});
}
function showList(){
  state.view='list';state.chat=null;if(state.timer){clearInterval(state.timer);state.timer=null}
  $('back').classList.add('hidden');$('new').classList.remove('hidden');$('gear').classList.remove('hidden');$('model').classList.add('hidden');$('composer').classList.add('hidden');
  $('title').textContent=L('Chats');
  api('/api/chats').then(function(r){return r.json()}).then(function(list){
    var h='<div class="list">'+(state.pilot?'<a href="#" id="pilotTop"><b>Pilot</b><br><small>'+L('Give your Mac a task')+'</small></a>':'')+(state.coding?'<a href="#" id="codeTop"><b>'+L('Code')+'</b><br><small>'+L('Coding agents on your Mac')+'</small></a>':'')+'<a href="#" id="newTop"><b>'+L('New chat')+'</b></a>';
    (list||[]).forEach(function(c){h+='<a href="#" data-id="'+esc(c.id)+'">'+esc(c.title||L('Untitled'))+'<br><small>'+new Date(c.updatedAt).toLocaleString()+'</small></a>'});
    $('main').innerHTML=h+'</div>';
    $('newTop').onclick=function(e){e.preventDefault();openChat(null)};
    if($('pilotTop'))$('pilotTop').onclick=function(e){e.preventDefault();showPilot()};
    if($('codeTop'))$('codeTop').onclick=function(e){e.preventDefault();showCode()};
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
  $('back').classList.remove('hidden');$('new').classList.add('hidden');$('gear').classList.add('hidden');$('model').classList.remove('hidden');$('composer').classList.remove('hidden');
  $('title').textContent=id?'…':L('New chat');
  if(!id){render([]);$('input').focus();return}
  api('/api/chat?id='+encodeURIComponent(id)).then(function(r){return r.json()}).then(function(c){state.chat.messages=c.messages||[];$('title').textContent=c.title;render(state.chat.messages)});
}
function send(){
  var text=$('input').value.trim();if(!text||state.busy)return;
  var spoken=state.voice;state.voice=false;
  $('input').value='';grow();
  var msgs=state.chat.messages;msgs.push({role:'user',content:text});var reply={role:'assistant',content:''};msgs.push(reply);
  render(msgs);state.busy=true;$('sendBtn').textContent='■';
  var statusEl=document.createElement('div');statusEl.className='status';statusEl.textContent=L('Thinking…');$('main').appendChild(statusEl);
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
  }).catch(function(e){if(e.name!=='AbortError')reply.error=e.message}).then(function(){state.busy=false;state.ctrl=null;$('sendBtn').textContent='↑';render(msgs);if(spoken&&reply.content)say(reply.content)});
}
function showPilot(){
  state.view='pilot';
  $('back').classList.remove('hidden');$('new').classList.add('hidden');$('gear').classList.add('hidden');$('model').classList.add('hidden');$('composer').classList.add('hidden');
  $('title').textContent='Pilot';
  $('main').innerHTML='<div class="row"><textarea id="ptask" rows="2" placeholder="'+esc(L('What should your Mac do?'))+'"></textarea>'+(canMic?'<button class="mic" id="pmic" aria-label="'+esc(L('Speak'))+'">🎙</button>':'')+'<button class="send" id="prun" aria-label="'+esc(L('Run'))+'">↑</button></div><div id="pstate"></div>';
  $('prun').onclick=function(){var t=$('ptask').value.trim();if(!t)return;state.pilotVoice=state.voice;state.voice=false;state.spokeAt=Date.now();pilotCall({action:'run',text:t});$('ptask').value=''};
  if($('pmic'))$('pmic').onclick=function(){mic($('pmic'),function(t){$('ptask').value=t;state.voice=true;$('prun').onclick()})};
  pilotCall(null);state.timer=setInterval(function(){pilotCall(null)},1500);
}
function pilotCall(body){
  api('/api/pilot',body?{method:'POST',body:JSON.stringify(body)}:{}).then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j}})}).then(function(x){
    if(state.view!=='pilot')return;var el=$('pstate');if(!el)return;
    if(!x.ok){el.innerHTML='<p class="err">'+esc(L(x.j.error||'Pilot is unavailable'))+'</p>';return}
    var s=x.j,h='';
    if(s.running)h+='<p><b>'+L('Working:')+'</b> '+esc(s.task)+'</p><div class="btns"><button class="btn2" data-a="stop">'+L('Stop')+'</button></div>';
    if(s.waiting==='approve')h+='<div class="ask"><b>'+esc(s.prompt)+'</b><div class="btns"><button class="btn" style="width:auto" data-a="answer" data-t="allow">'+L('Allow')+'</button>'+(s.app?'<button class="btn2" data-a="answer" data-t="allow_app">'+esc(L('Allow in {app}',{app:s.app}))+'</button>':'')+'<button class="btn2" data-a="answer" data-t="skip">'+L('Skip')+'</button><button class="btn2" data-a="answer" data-t="stop">'+L('Stop')+'</button></div></div>';
    if(s.waiting==='question')h+='<div class="ask"><b>'+esc(s.prompt)+'</b><div class="row"><textarea id="pans" rows="1" placeholder="'+esc(L('Your answer'))+'"></textarea>'+(canMic?'<button class="mic" id="pansm" aria-label="'+esc(L('Speak'))+'">🎙</button>':'')+'<button class="send" id="pansb">↑</button></div></div>';
    // A spoken task gets its questions and its result read aloud.
    if(state.pilotVoice){
      if(s.waiting&&s.prompt&&state.asked!==s.prompt){state.asked=s.prompt;say(s.prompt)}
      var fin=(s.log||[]).filter(function(e){return (e.kind==='done'||e.kind==='error')&&e.time>=state.spokeAt});
      if(fin.length&&!s.running){state.pilotVoice=false;say(fin[fin.length-1].text)}
    }
    h+='<div class="pilot-log">'+(s.log||[]).slice().reverse().map(function(e){return '<div>'+esc(e.text)+'</div>'}).join('')+'</div>';
    var keep=document.activeElement&&document.activeElement.id==='pans'?$('pans').value:null;
    el.innerHTML=h;
    if(keep!==null&&$('pans')){$('pans').value=keep;$('pans').focus()}
    Array.prototype.forEach.call(el.querySelectorAll('button[data-a]'),function(b){b.onclick=function(){pilotCall({action:b.getAttribute('data-a'),text:b.getAttribute('data-t')||''})}});
    if($('pansb'))$('pansb').onclick=function(){var t=$('pans').value.trim();if(t)pilotCall({action:'answer',text:t})};
    // A spoken answer goes in the box; you check it and send it.
    if($('pansm'))$('pansm').onclick=function(){var b=$('pansm');mic(b,function(t){if($('pans')){$('pans').value=t;$('pans').focus()}})};
  }).catch(function(){});
}
// ---- Coding agents ----
function agentName(a){return a==='codex'?'Codex':'Claude Code'}
function shortPath(p){return String(p).replace(/^\/Users\/[^\/]+/,'~')}
function codeStatus(st){return {starting:L('Starting…'),working:L('Working…'),waiting:L('Needs your OK'),idle:L('Waiting for your next message'),stopped:L('Ended'),error:L('Stopped with an error')}[st]||st}
function codeCall(body){return api('/api/coding',body?{method:'POST',body:JSON.stringify(body)}:{}).then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j}})})}
function showCode(){
  state.view='code';if(state.timer){clearInterval(state.timer);state.timer=null}
  $('back').classList.remove('hidden');$('new').classList.add('hidden');$('gear').classList.add('hidden');$('model').classList.add('hidden');$('composer').classList.add('hidden');
  $('title').textContent=L('Code');
  $('main').innerHTML='<div id="cform" class="code-form"></div><div id="clist" class="list"></div>';
  var formDone=false;
  function load(){codeCall(null).then(function(x){
    if(state.view!=='code')return;
    if(!x.ok){$('main').innerHTML='<p class="err">'+esc(L(x.j.error||'Coding agents are unavailable'))+'</p>';return}
    var d=x.j;
    if(!formDone){formDone=true;
      if(!(d.agents||[]).length)$('cform').innerHTML='<p class="meta">'+L('No coding agent on this Mac yet. Install Claude Code or Codex on the Mac.')+'</p>';
      else if(!(d.folders||[]).length)$('cform').innerHTML='<p class="meta">'+L('Add a project folder on your Mac first: Owlbright → Settings → Coding.')+'</p>';
      else{
        $('cform').innerHTML='<select id="cagent">'+d.agents.map(function(a){return '<option value="'+esc(a)+'">'+esc(agentName(a))+'</option>'}).join('')+'</select>'+
          '<select id="cfolder">'+d.folders.map(function(f){return '<option value="'+esc(f)+'">'+esc(shortPath(f))+'</option>'}).join('')+'</select>'+
          '<div class="row"><textarea id="ctask" rows="2" placeholder="'+esc(L('What should it do?'))+'"></textarea>'+(canMic?'<button class="mic" id="cmic" aria-label="'+esc(L('Speak'))+'">🎙</button>':'')+'<button class="send" id="cstart" aria-label="'+esc(L('Start'))+'">↑</button></div><p class="err" id="cerr"></p>';
        $('cstart').onclick=function(){var t=$('ctask').value.trim();if(!t)return;var spoken=state.voice;state.voice=false;$('cstart').disabled=true;
          codeCall({action:'start',agent:$('cagent').value,folder:$('cfolder').value,text:t}).then(function(x){$('cstart').disabled=false;
            if(!x.ok){$('cerr').textContent=L(x.j.error||'Coding agents are unavailable');return}
            state.codeVoice=spoken;state.codeSaid='';showCodeSession(x.j.id)})};
        if($('cmic'))$('cmic').onclick=function(){mic($('cmic'),function(t){$('ctask').value=t;state.voice=true;$('cstart').onclick()})};
      }
    }
    $('clist').innerHTML=(d.sessions||[]).map(function(c){return '<a href="#" data-id="'+esc(c.id)+'">'+esc(c.title)+'<br><small class="'+(c.status==='waiting'?'wait':'')+'">'+esc(agentName(c.agent))+' · '+esc(codeStatus(c.status))+'</small></a>'}).join('');
    Array.prototype.forEach.call($('clist').querySelectorAll('a[data-id]'),function(a){a.onclick=function(e){e.preventDefault();showCodeSession(a.getAttribute('data-id'))}});
  }).catch(function(){})}
  load();state.timer=setInterval(load,3000);
}
function showCodeSession(id){
  state.view='codes';state.codeId=id;state.codeAsk='';if(state.timer){clearInterval(state.timer);state.timer=null}
  $('back').classList.remove('hidden');$('new').classList.add('hidden');$('gear').classList.add('hidden');$('model').classList.add('hidden');$('composer').classList.add('hidden');
  $('title').textContent='…';
  $('main').innerHTML='<p class="meta" id="chead"></p><div id="clog" class="code-log"></div><div id="cask"></div><div id="cbar"></div><p class="err" id="cerr"></p>';
  var barLive=null;
  function act(body){body.id=id;codeCall(body).then(function(x){if(!x.ok)$('cerr').textContent=L(x.j.error||'Coding agents are unavailable');else{$('cerr').textContent='';draw(x.j)}})}
  function draw(c){
    if(state.view!=='codes'||state.codeId!==id)return;
    $('title').textContent=c.title;
    $('chead').innerHTML=esc(agentName(c.agent))+' · '+esc(shortPath(c.folder))+' · <span class="'+(c.status==='waiting'?'wait':'')+'">'+esc(codeStatus(c.status))+'</span>';
    var atBottom=$('main').scrollHeight-$('main').scrollTop-$('main').clientHeight<60;
    $('clog').innerHTML=(c.log||[]).slice(-80).map(function(e){
      var t=esc(e.text);
      switch(e.kind){case 'user':return '<div class="u">'+t+'</div>';case 'text':return '<div class="t">'+t+'</div>';case 'tool':return '<div class="k">'+t+'</div>';
        case 'ask':return '<div class="a wait">'+L('Asked')+': '+t+'</div>';case 'answer':return '<div class="a">'+t+'</div>';case 'error':return '<div class="e">'+t+'</div>';
        case 'done':return '<div class="d">'+L('Finished')+'</div>'+(e.text?'<div class="t">'+t+'</div>':'')}
      return '';
    }).join('')+(c.status==='working'?'<div class="status">'+L('Working…')+'</div>':'');
    var a=c.ask;
    if(!a){$('cask').innerHTML='';state.codeAsk=''}
    else if(state.codeAsk!==a.id){
      state.codeAsk=a.id;
      var h='<div class="ask"><b>'+esc(a.title)+'</b>'+(a.detail?'<pre>'+esc(a.detail)+'</pre>':'');
      if(a.kind==='question'){
        h+=(a.options&&a.options.length?'<div class="btns" style="margin-bottom:8px">'+a.options.map(function(o){return '<button class="btn2" data-d="answer" data-t="'+esc(o)+'">'+esc(o)+'</button>'}).join('')+'</div>':'')+
          '<div class="row"><textarea id="cans" rows="1" placeholder="'+esc(L('Your answer'))+'"></textarea><button class="send" id="cansb">↑</button></div>';
      }else{
        h+='<div class="btns"><button class="btn" style="width:auto" data-d="allow">'+L('Allow')+'</button>'+(a.session?'<button class="btn2" data-d="allow_session">'+L('Allow for this session')+'</button>':'')+'<button class="btn2" data-d="deny">'+L('Decline')+'</button><button class="btn2" data-d="stop">'+L('Stop')+'</button></div>';
      }
      $('cask').innerHTML=h+'</div>';
      Array.prototype.forEach.call($('cask').querySelectorAll('button[data-d]'),function(b){b.onclick=function(){act({action:'answer',askId:a.id,decision:b.getAttribute('data-d'),text:b.getAttribute('data-t')||''})}});
      if($('cansb'))$('cansb').onclick=function(){var t=$('cans').value.trim();if(t)act({action:'answer',askId:a.id,decision:'answer',text:t})};
      if(state.codeVoice&&state.codeSaid!==a.id){state.codeSaid=a.id;say(a.title)}
    }
    var live=c.status!=='stopped'&&c.status!=='error';
    if(barLive!==live){barLive=live;
      $('cbar').innerHTML=live?'<div class="row" style="margin-top:12px"><textarea id="cmsg" rows="1" placeholder="'+esc(L('Add an instruction'))+'"></textarea>'+(canMic?'<button class="mic" id="cmsgm" aria-label="'+esc(L('Speak'))+'">🎙</button>':'')+'<button class="send" id="cmsgb">↑</button></div><div class="btns" style="margin-top:10px"><button class="btn2" id="cstop">'+L('Stop')+'</button><button class="btn2" id="cend">'+L('End')+'</button></div>':'';
      if(live){
        $('cmsgb').onclick=function(){var t=$('cmsg').value.trim();if(!t)return;state.codeVoice=state.voice;state.voice=false;$('cmsg').value='';act({action:'send',text:t})};
        if($('cmsgm'))$('cmsgm').onclick=function(){mic($('cmsgm'),function(t){$('cmsg').value=t;state.voice=true;$('cmsgb').onclick()})};
        $('cstop').onclick=function(){act({action:'stop'})};$('cend').onclick=function(){act({action:'end'})};
      }
    }
    // A spoken task gets its result read aloud.
    var last=(c.log||[])[(c.log||[]).length-1];
    if(state.codeVoice&&c.status==='idle'&&last&&last.kind==='done'&&state.codeSaid!=='done'+last.at){state.codeSaid='done'+last.at;state.codeVoice=false;
      var said=last.text;if(!said){for(var i=c.log.length-2;i>=0;i--){if(c.log[i].kind==='text'){said=c.log[i].text;break}}}if(said)say(said)}
    if(atBottom)$('main').scrollTop=$('main').scrollHeight;
  }
  function load(){api('/api/coding?id='+encodeURIComponent(id)).then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j}})}).then(function(x){if(x.ok)draw(x.j);else if(state.view==='codes')$('cerr').textContent=L(x.j.error||'Coding agents are unavailable')}).catch(function(){})}
  load();state.timer=setInterval(load,1500);
}
// ---- This phone: notifications, reading aloud, sign out ----
function b64ToBytes(s){s=s.replace(/-/g,'+').replace(/_/g,'/');while(s.length%4)s+='=';var b=atob(s),a=new Uint8Array(b.length);for(var i=0;i<b.length;i++)a[i]=b.charCodeAt(i);return a}
function speakOn(){return localStorage.getItem('owl_speak')!=='off'}
function showSettings(){
  state.view='settings';if(state.timer){clearInterval(state.timer);state.timer=null}
  $('back').classList.remove('hidden');$('new').classList.add('hidden');$('gear').classList.add('hidden');$('model').classList.add('hidden');$('composer').classList.add('hidden');
  $('title').textContent=L('This phone');
  var ios=/iPhone|iPad/.test(navigator.userAgent),standalone=window.navigator.standalone||matchMedia('(display-mode: standalone)').matches;
  var n='<section><h3>'+L('Notifications')+'</h3><p>'+L('Get a notification when Pilot needs your answer or finishes a task you gave it from this phone or a schedule. It only says that Pilot needs you, never what is on your screen.')+'</p>';
  if(!window.isSecureContext)n+='<p>'+L('Turn on HTTPS in Owlbright on your Mac (Settings → Phone), then open the new address on this phone.')+'</p>';
  else if(ios&&!standalone)n+='<p>'+L('First add this page to your Home Screen (Share → Add to Home Screen), then open Owlbright from there.')+'</p>';
  else if(!('PushManager' in window)||!('serviceWorker' in navigator))n+='<p>'+esc(L("This browser can't show notifications from web pages."))+'</p>';
  else n+='<p id="nstate"></p><div class="btns"><button class="btn" style="width:auto" id="non">'+L('Turn on')+'</button><button class="btn2 hidden" id="ntest">'+L('Send a test')+'</button><button class="btn2 hidden" id="noff">'+L('Turn off')+'</button></div>';
  n+='<p class="err" id="nerr"></p></section>';
  n+='<section><h3>'+L('Voice')+'</h3>'+(canMic?'<p>'+L('Tap 🎙 to talk, tap again to send. The recording is turned into text by whisper on your Mac.')+'</p>':'<p>'+L('The microphone needs HTTPS. Turn it on in Owlbright on your Mac (Settings → Phone).')+'</p>')+
    '<label><input type="checkbox" id="speak"'+(speakOn()?' checked':'')+'> '+L('Read answers aloud when I speak')+'</label></section>';
  n+='<section><h3>'+L('This phone')+'</h3><p>'+L('Signing out removes this phone from your Mac. You can pair it again any time.')+'</p><div class="btns"><button class="btn2" id="signout">'+L('Sign out')+'</button></div></section>';
  $('main').innerHTML='<div class="set">'+n+'</div>';
  $('speak').onchange=function(){localStorage.setItem('owl_speak',this.checked?'on':'off')};
  $('signout').onclick=function(){api('/api/signout',{method:'POST',body:'{}'}).then(function(){showPair()})};
  if(!$('non'))return;
  function err(e){$('nerr').textContent=L(e&&e.message?e.message:String(e||''))}
  function refresh(){navigator.serviceWorker.ready.then(function(reg){return reg.pushManager.getSubscription()}).then(function(sub){
    $('nstate').textContent=sub?L('On for this phone.'):(window.Notification&&Notification.permission==='denied'?L("Blocked. Allow notifications for Owlbright in the phone's settings."):L('Off.'));
    $('non').classList.toggle('hidden',!!sub);$('ntest').classList.toggle('hidden',!sub);$('noff').classList.toggle('hidden',!sub)})}
  refresh();
  $('non').onclick=function(){err('');Notification.requestPermission().then(function(p){
    if(p!=='granted')throw new Error("Notifications weren't allowed.");
    return Promise.all([navigator.serviceWorker.ready,api('/api/push/key').then(function(r){return r.json()})]);
  }).then(function(x){return x[0].pushManager.subscribe({userVisibleOnly:true,applicationServerKey:b64ToBytes(x[1].key)})
  }).then(function(sub){var j=sub.toJSON();j.action='subscribe';return api('/api/push',{method:'POST',body:JSON.stringify(j)}).then(function(r){if(!r.ok)return r.json().then(function(e){throw new Error(e.error)})})
  }).then(refresh).catch(err)};
  $('ntest').onclick=function(){err('');api('/api/push',{method:'POST',body:JSON.stringify({action:'test'})}).then(function(r){if(!r.ok)return r.json().then(function(e){throw new Error(e.error)})}).catch(err)};
  $('noff').onclick=function(){err('');navigator.serviceWorker.ready.then(function(reg){return reg.pushManager.getSubscription()}).then(function(sub){return sub&&sub.unsubscribe()}).then(function(){return api('/api/push',{method:'POST',body:JSON.stringify({action:'unsubscribe'})})}).then(refresh).catch(err)};
}
// ---- Voice: record 16 kHz mono WAV, transcribe on the Mac, read replies aloud ----
var rec=null;
function mic(btn,done){
  if(rec){rec.stop();return}
  if(window.speechSynthesis)speechSynthesis.cancel();
  navigator.mediaDevices.getUserMedia({audio:{channelCount:1,echoCancellation:true,noiseSuppression:true}}).then(function(stream){
    var Ctx=window.AudioContext||window.webkitAudioContext,ctx=new Ctx(),src=ctx.createMediaStreamSource(stream),proc=ctx.createScriptProcessor(4096,1,1),chunks=[],len=0;
    proc.onaudioprocess=function(e){var d=e.inputBuffer.getChannelData(0);chunks.push(new Float32Array(d));len+=d.length;if(len>ctx.sampleRate*300)rec.stop()};
    src.connect(proc);proc.connect(ctx.destination);btn.classList.add('rec');btn.textContent='■';
    rec={stop:function(){
      rec=null;proc.disconnect();src.disconnect();stream.getTracks().forEach(function(t){t.stop()});
      var rate=ctx.sampleRate;ctx.close();btn.classList.remove('rec');btn.textContent='🎙';
      if(len<rate*0.3)return;
      btn.classList.add('busy');btn.disabled=true;
      fetch('/api/transcribe',{method:'POST',credentials:'same-origin',headers:{'X-Owlbright':'1','Content-Type':'audio/wav'},body:wav(chunks,len,rate)}).then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j}})}).then(function(x){
        if(!x.ok)throw new Error(x.j.error||"Couldn't understand that");
        if(x.j.text)done(x.j.text);
      }).catch(function(e){alertLine(L(e.message))}).then(function(){btn.classList.remove('busy');btn.disabled=false});
    }};
  }).catch(function(){alertLine(L('Allow the microphone for this page to talk to Owlbright.'))});
}
function wav(chunks,len,rate){
  var out=Math.floor(len*16000/rate),pcm=new Int16Array(out),flat=new Float32Array(len),o=0;
  chunks.forEach(function(c){flat.set(c,o);o+=c.length});
  var step=rate/16000;
  for(var i=0;i<out;i++){var a=Math.floor(i*step),b=Math.min(len,Math.floor((i+1)*step)),sum=0;for(var j=a;j<b;j++)sum+=flat[j];var v=b>a?sum/(b-a):0;pcm[i]=Math.max(-1,Math.min(1,v))*32767}
  var buf=new ArrayBuffer(44+out*2),dv=new DataView(buf);
  function str(p,s){for(var k=0;k<s.length;k++)dv.setUint8(p+k,s.charCodeAt(k))}
  str(0,'RIFF');dv.setUint32(4,36+out*2,true);str(8,'WAVEfmt ');dv.setUint32(16,16,true);dv.setUint16(20,1,true);dv.setUint16(22,1,true);
  dv.setUint32(24,16000,true);dv.setUint32(28,32000,true);dv.setUint16(32,2,true);dv.setUint16(34,16,true);str(36,'data');dv.setUint32(40,out*2,true);
  new Int16Array(buf,44).set(pcm);return new Blob([buf],{type:'audio/wav'});
}
function say(text){
  if(!speakOn()||!window.speechSynthesis)return;
  var t=String(text).split(/` + "```" + `/).filter(function(_,i){return i%2===0}).join(' ').replace(/[*_#>` + "`" + `]/g,'').slice(0,1500);
  var u=new SpeechSynthesisUtterance(t);u.lang=document.documentElement.lang;speechSynthesis.speak(u);
}
function alertLine(msg){var p=document.createElement('p');p.className='err';p.textContent=msg;$('main').appendChild(p);$('main').scrollTop=$('main').scrollHeight;setTimeout(function(){p.remove()},6000)}
function grow(){var t=$('input');t.style.height='auto';t.style.height=Math.min(t.scrollHeight,140)+'px'}
$('input').addEventListener('input',grow);
$('sendBtn').onclick=function(){if(state.busy&&state.ctrl){state.ctrl.abort();return}send()};
$('back').onclick=function(){if(state.view==='codes')showCode();else showList()};$('new').onclick=function(){openChat(null)};$('gear').onclick=showSettings;
if(canMic){$('micBtn').classList.remove('hidden');$('micBtn').onclick=function(){mic($('micBtn'),function(t){$('input').value=t;grow();state.voice=true;send()})}}
boot();
})();
</script>
</body>
</html>`

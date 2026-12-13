'use strict';
const icons = {
 grid:'<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>',
 server:'<rect x="3" y="3" width="18" height="7" rx="2"/><rect x="3" y="14" width="18" height="7" rx="2"/><path d="M7 6.5h1m-1 11h1"/>',
 listen:'<circle cx="12" cy="12" r="2"/><path d="M7 7a7 7 0 0 0 0 10M17 7a7 7 0 0 1 0 10M4 4a12 12 0 0 0 0 16M20 4a12 12 0 0 1 0 16"/>',
 route:'<circle cx="5" cy="6" r="2"/><circle cx="19" cy="18" r="2"/><path d="M8 6h8a3 3 0 0 1 0 6H8a3 3 0 0 0 0 6h8"/>',
 pulse:'<path d="M2 12h5l3-8 4 16 3-8h5"/>', history:'<path d="M3 10a9 9 0 1 1 1 7M3 4v6h6m3-4v7l4 2"/>',
 globe:'<circle cx="12" cy="12" r="9"/><ellipse cx="12" cy="12" rx="4" ry="9"/><path d="M3 12h18"/>'
};
const icon=k=>'<svg aria-hidden="true" class="icon" viewBox="0 0 24 24">'+icons[k]+'</svg>';
const pages={'Overview':'grid','Relay agents':'server','Listeners':'listen','Routes':'route','Health':'pulse','Deployment history':'history'};
const $=s=>document.querySelector(s);
const escapeHtml=s=>String(s).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const agents=[['cn-entry-01','Guangzhou','China entry','192.0.2.10'],['hk-transit-01','Hong Kong','HK transit','192.0.2.20']];
const seeds=[{id:'hk',name:'Singapore via Hong Kong',port:24443,mode:'hk',state:'Enabled'},{id:'direct',name:'Singapore direct',port:24444,mode:'direct',state:'Enabled'}];
const key='xboardrelayplus.panel.v1';
let routes=seeds.map(r=>({...r})), page='Overview', selected='hk';
try{const saved=JSON.parse(localStorage.getItem(key));if(Array.isArray(saved)&&saved.length&&saved.every(r=>r&&typeof r.name==='string'&&typeof r.id==='string'&&['hk','direct'].includes(r.mode)&&Number.isInteger(r.port)&&['Enabled','Draft'].includes(r.state)))routes=saved;}catch{}
const mode=r=>r.mode==='hk'?'Via Hong Kong':'Direct';
const badge=s=>'<span class="pill '+(['Draft','Unmeasured'].includes(s)?'off':'')+'">'+escapeHtml(s)+'</span>';
const table=(headers,rows)=>'<div class="scroll"><table><thead><tr>'+headers.map(h=>'<th>'+h+'</th>').join('')+'</tr></thead><tbody>'+rows.map(row=>'<tr>'+row.map(v=>'<td>'+v+'</td>').join('')+'</tr>').join('')+'</tbody></table></div>';
const card=(title,content,action='')=>'<article class="card"><div class="row pad"><h2>'+title+'</h2>'+action+'</div>'+content+'</article>';
const btn=(r)=>'<button class="tablebtn" data-detail="'+escapeHtml(r.id)+'">'+escapeHtml(r.name)+'</button>';
const list=rs=>table(['Listener','Entry port','Route mode','Logical exit','State'],rs.map(r=>[btn(r),'<code>:'+r.port+' / TCP</code>',mode(r),'<code>sg-node-01</code>',badge(r.state)]));
function topology(){
 const r=routes.find(r=>r.id===selected)||routes[0];
 const hop=(i,city,id)=>'<div class="hop"><i>'+icon(i)+'</i><b>'+city+'</b><em>'+id+'</em></div>';
 const wire=t=>'<div class="wire">'+t+'</div>';
 const measured=r.state==='Enabled';
 return '<article class="card map"><div class="row"><div><small>NETWORK TOPOLOGY</small><h2>Forwarding path</h2></div><select aria-label="Preview listener" id="path">'+routes.map(x=>'<option value="'+escapeHtml(x.id)+'" '+(x.id===r.id?'selected':'')+'>'+escapeHtml(x.name)+'</option>').join('')+'</select></div><div class="flow">'+hop('server','Guangzhou','cn-entry-01')+(r.mode==='hk'?wire(measured?'18 ms':'—')+hop('route','Hong Kong','hk-transit-01'):'')+wire(measured?(r.mode==='hk'?'34 ms':'64 ms'):'—')+hop('globe','Singapore','sg-node-01')+'</div><div class="row foot"><span>TCP · '+(r.mode==='hk'?'HK transit':'Direct path')+'</span><span>'+(measured?'Sample link RTTs · 09:40 UTC':'Draft · awaiting probes')+'</span></div></article>';
}
function overview(){
 const stats=[['Relay agents','2','Both online','server'],['Active listeners',routes.filter(r=>r.state==='Enabled').length,'TCP forwarding','listen'],['Healthy paths','2 / 2','Last sample probe','pulse'],['Connections','1,284','Established streams','route']];
 return '<div class="stats">'+stats.map(([label,v,sub,i])=>'<div class="stat"><div class="row">'+label+icon(i)+'</div><div class="value">'+v+'</div><em>'+sub+'</em></div>').join('')+'</div>'+topology()+card('Listeners',list(routes.slice(0,5)),'<button class="link" data-page="Listeners">View all →</button>');
}
function content(){
 switch(page){
 case 'Overview':return overview();
 case 'Relay agents':return card('Agent inventory',table(['Agent','Region','Role','Public address','Control channel','Applied revision'],agents.map(([id,city,role,addr])=>['<code>'+id+'</code>',city,role,'<code>'+addr+'</code>',badge('Online'),'r42'])));
 case 'Listeners':return card('Entry listeners',list(routes));
 case 'Routes':return topology()+card('Route sets',table(['Listener','Mode','Exit target','Selection','Cross-mode fallback'],routes.map(r=>[btn(r),mode(r),'sg-node-01','Manual','Off'])));
 case 'Health':return card('End-to-end probes',table(['Forwarding path','Probe endpoints','TCP connect','Sample time','Status'],seeds.map((r,i)=>[mode(r),'Guangzhou → Singapore',i?'64 ms':'53 ms','09:40 UTC',badge('Healthy')])))+card('Control channel',table(['Agent','Heartbeat sample','Status'],agents.map(a=>[a[0],'09:40 UTC',badge('Online')])));
 case 'Deployment history':return card('Sample deployment · r42',table(['Time (UTC)','Stage','Target','Result'],[['09:39:52','Activate entry listener','cn-entry-01',badge('Applied')],['09:39:48','Verify SG reachability','sg-node-01',badge('Passed')],['09:39:42','Apply transit configuration','hk-transit-01',badge('Applied')]]));
 }
}
const descriptions={'Overview':'Monitor relay infrastructure and forwarding paths.','Relay agents':'Entry and transit agents in the sample workspace.','Listeners':'Manage TCP entry ports and preview subscriber endpoints.','Routes':'Inspect authorized forwarding paths to the Singapore exit.','Health':'Sample forwarding probes and agent heartbeats.','Deployment history':'Review the order and outcome of applied revisions.'};
function render(){
 $('#crumb').textContent=page;document.title=page+' · XboardRelayPlus';
 $('#nav').innerHTML=Object.entries(pages).map(([name,i])=>'<button data-page="'+name+'" class="'+(page===name?'active':'')+'" '+(page===name?'aria-current="page"':'')+'>'+icon(i)+name+'</button>').join('');
 $('#page').innerHTML='<div class="heading"><div><h1>'+(page==='Overview'?'Relay overview':page)+'</h1><p>'+descriptions[page]+'</p></div>'+(['Overview','Listeners','Routes'].includes(page)?'<button class="primary" id="create">＋ New listener</button>':'')+'</div>'+content();
}
const dialog=$('#dialog'),form=$('#editor');
function show(html){form.innerHTML=html;if(!dialog.open)dialog.showModal();}
function detail(r){
 const values=[['Entry endpoint','192.0.2.10:'+r.port],['Route mode',mode(r)],['Exit destination','198.51.100.30:443'],['Logical exit','sg-node-01'],['Protocol identity','VLESS · exit UUID preserved'],['TLS server name','sg.example.test'],['Cross-mode fallback','Off'],['Configuration',r.state]];
 show('<h2>'+escapeHtml(r.name)+'</h2><p>Subscription preview</p><dl>'+values.map(([k,v])=>'<dt>'+k+'</dt><dd>'+escapeHtml(v)+'</dd>').join('')+'</dl><div class="actions"><button type="button" class="secondary" data-close>Close</button><button type="button" class="primary" data-edit="'+escapeHtml(r.id)+'">Edit listener</button></div>');
}
function edit(r){
 show('<h2>'+(r?'Edit':'New')+' listener</h2><p>Save a local draft for the Guangzhou entry agent.</p><label>Listener name<input required maxlength="64" name="label" value="'+escapeHtml(r?.name||'')+'"></label><label>Route mode<select name="mode"><option value="hk">Via Hong Kong</option><option value="direct">Direct to Singapore</option></select></label><label>Entry TCP port<input required name="port" type="number" min="1024" max="65535" value="'+(r?.port||'')+'"></label><p>Exit target · sg-node-01<br>Cross-mode fallback · Off</p><p class="error" role="alert"></p><div class="actions"><button class="secondary" type="button" data-close>Cancel</button><button class="primary" type="submit">Save draft</button></div>');
 form.dataset.id=r?.id||'';form.elements.mode.value=r?.mode||'hk';
}
form.onsubmit=e=>{
 e.preventDefault();const id=form.dataset.id;const fields=new FormData(form);const name=String(fields.get('label')).trim(),port=Number(fields.get('port'));
 const error=form.querySelector('.error');if(!error)return;
 if(!name){error.textContent='Enter a listener name.';return;}
 if(routes.some(r=>r.port===port&&r.id!==id)){error.textContent='This TCP port is already reserved on cn-entry-01.';return;}
 const route={id:id||crypto.randomUUID(),name,port,mode:fields.get('mode'),state:'Draft'};
 const next=id?routes.map(r=>r.id===id?route:r):[...routes,route];
 try{localStorage.setItem(key,JSON.stringify(next));}catch{error.textContent='Browser storage is unavailable. The draft could not be saved.';return;}
 routes=next;selected=route.id;dialog.close();page='Listeners';render();
};
document.addEventListener('click',e=>{
 const b=e.target.closest('button');if(!b)return;
 if(b.dataset.page){page=b.dataset.page;$('#rail').classList.remove('open');render();}
 else if(b.id==='menu')$('#rail').classList.toggle('open');
 else if(b.id==='create')edit();
 else if(b.hasAttribute('data-close'))dialog.close();
 else if(b.dataset.detail)detail(routes.find(r=>r.id===b.dataset.detail));
 else if(b.dataset.edit)edit(routes.find(r=>r.id===b.dataset.edit));
});
document.addEventListener('change',e=>{if(e.target.id==='path'){selected=e.target.value;render();$('#path').focus();}});
render();

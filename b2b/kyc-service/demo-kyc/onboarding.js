/* Local demo. Production must inject an authenticated backend bridge; never an org secret. */
(() => {
 'use strict';
 const config = window.kycJourneyConfig || {};
 const local = ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname);
 const base = config.baseURL || (local ? '/v1/kyc' : '/api/kyc');
 const headers = local ? (config.headers || {'PYPSX-ORG-API-KEY-ID':'KYC_DEV','PYPSX-ORG-API-SECRET-KEY':'dev-secret'}) : {};
 const el = id => document.getElementById(id);
 let application = '', path = 'new', mode = 'registration', busy = false;
 function message(text, error = false) { el('message').textContent = text; el('message').dataset.error = String(error); }
 async function api(method, endpoint, body) {
  const response = await fetch(base + endpoint, {method, headers:{...headers,'Content-Type':'application/json'}, body:body === undefined ? undefined : JSON.stringify(body)});
  const data = response.status === 204 ? {} : await response.json();
  if (!response.ok) throw new Error(data.detail || 'The request could not be completed.');
  return data;
 }
 const route = suffix => '/applications/' + encodeURIComponent(application) + suffix;
 function show(id) { ['new-screen','existing-screen','codes-screen','progress-screen'].forEach(k => el(k).hidden = k !== id); }
 function select(which) { path = which; show(which === 'new' ? 'new-screen' : 'existing-screen'); el('choose-new').setAttribute('aria-pressed',String(which === 'new')); el('choose-existing').setAttribute('aria-pressed',String(which === 'existing')); message(''); }
 function pending(codeMode) { mode=codeMode; show('codes-screen'); el('codes-title').textContent = mode === 'reset' ? 'Reset your Asaan Connect password' : 'Verify your email and mobile'; el('reset-password').hidden = mode !== 'reset'; el('registration-agreement').hidden=mode === 'reset'; }
 async function start(cnic) { const result = await api('POST','/applications',{cnic,broker_code:config.brokerCode || el('broker-code').value}); application=result.id; el('application-id').value=application; return result; }
 async function job(endpoint, body) {
  const queued = await api('POST',route(endpoint),body);
  return wait(queued.job_id);
 }
 async function wait(id) {
  // Match the existing demo's bounded interactive job polling. No automatic resend.
  const deadline = Date.now()+240000;
  while(Date.now()<deadline) {
   const status=await api('GET',route('/jobs/'+encodeURIComponent(id)));
   if(status.done) { if(!status.succeeded && !status.result?.next) throw new Error(status.error || 'Asaan Connect could not complete this step.'); return status.result || {}; }
   await new Promise(resolve=>setTimeout(resolve,1000));
  }
  throw new Error('This step is taking longer than expected. Check for updates before sending it again.');
 }
 async function refresh() {
  const data=await api('GET',route('/journey'));
  renderRequirements(data.requirements);
  document.querySelectorAll('[data-broker]').forEach(n=>n.textContent=data.broker_name || 'your broker');
  el('reuse').hidden=!(data.credential_reuse_allowed || el('source-application-id').value);
  if(data.next==='registration_codes') {pending('registration');return data;}
  if(data.next==='reset') {pending('reset');return data;}
  if(['register','sign_in'].includes(data.next)) {select(data.screen==='new_account'?'new':'existing');return data;}
  show('progress-screen');el('issue-date').hidden=data.next!=='issue_date';el('bio-check').hidden=data.next!=='biometric';
  const copy={
   login_requirements:['Asaan Connect needs another sign-in step','Please check the additional sign-in requirements below. A changed verification process needs support review before it can be completed here.'],
   issue_date:['Confirm your CNIC date of issue','Enter the date printed on your CNIC. We will ask Asaan Connect to continue automatically.'],
   biometric:['Complete the check in Asaan Connect','Asaan Connect asked you to complete a biometric or liveness check in its app. Complete it there, then continue here.'],
   identity:['Verify your contact details','Continue the email, mobile and bank verification steps in your partner’s identity form.'],
   form:['Your profile is ready','Continue your partner’s application form. Any newly requested information or documents appear below.'],
   submitted:['Your broker application is being processed','We have matched the submitted application to this broker.'],
   broker_account:['Open an account with this broker','Your Asaan Connect profile already exists. This broker needs a separate application, profile-sharing consent and its own risk answers. Continue through the partner’s broker-linking form.'],
   broker_review:['We need to confirm your broker connection','Your existing account could not be safely matched to the selected broker. Support needs to check it before we continue.']
  }[data.next] || ['Check your application','Your application needs another step. Check for updates or contact support.'];
  el('progress-title').textContent=copy[0];el('progress-detail').textContent=copy[1];return data;
 }
 function renderRequirements(snapshots=[]) {
  const root=el('requirements');root.replaceChildren();el('requirements-screen').hidden=!snapshots.length;
  el('requirement-note').textContent='These are the latest requirements from Asaan Connect. If its form has changed, support may need to check a new question or document before we can continue.';
  for(const snapshot of snapshots) for(const item of snapshot.items) {
   const card=document.createElement('div');card.className='requirement';card.dataset.requirementId=item.id;
   const title=document.createElement('strong');title.textContent=item.label;card.append(title);
   const state=document.createElement('p');state.className='tag';state.textContent=item.review_required?'Support review needed':item.answer_saved?(item.kind==='document'?'Saved for submission':'Saved; support review needed'):item.needs_input?'Information needed':item.required?'Already provided':'Optional';card.append(state);
   if(item.review_required) { const note=document.createElement('p');note.textContent=item.reason==='required_locked_value_missing'?'Asaan Connect requires a locked value that is missing. We cannot fill this in for you.':'Support needs to check this new requirement before we can continue. It has not been skipped.';card.append(note); }
   if(item.answer_saved && item.kind!=='document'){const note=document.createElement('p');note.textContent='Your answer is saved. Support needs to review this new question before it can be sent to Asaan Connect.';card.append(note);}
   if(!item.answer_saved && item.needs_input && !item.readonly && !item.review_required && !['document','otp','password','notice'].includes(item.kind)) {
    const input=document.createElement(item.options?.length?'select':item.kind==='textarea'?'textarea':'input');
    input.setAttribute('aria-label',item.label);input.dataset.answerId=item.id;input.dataset.answerSource=snapshot.source;
    if(item.options?.length) {const empty=document.createElement('option');empty.value='';empty.textContent='Choose an answer';input.append(empty);for(const option of item.options){const node=document.createElement('option');node.value=option.code;node.textContent=option.label;input.append(node);}}
    else if(input.tagName==='INPUT')input.type=['email','tel','number','date'].includes(item.kind)?item.kind:'text';
    input.required=item.required;card.append(input);
    if(item.answer_saved){const note=document.createElement('p');note.textContent='Your answer is saved. Support needs to review this new question before it can be sent to Asaan Connect.';card.append(note);}
   }
if(item.kind==='document' && item.needs_input && item.mapping_known && !item.review_required) {
    const file=document.createElement('input');file.type='file';file.accept='image/jpeg,image/png,application/pdf';file.setAttribute('aria-label',item.label);card.append(file);
    const upload=document.createElement('button');upload.textContent='Save document';upload.onclick=()=>void run(async()=>{
     if(!file.files?.length)throw new Error('Choose a document first.');const selected=file.files[0];
     const data=await new Promise((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>resolve(String(reader.result).split(',')[1]);reader.onerror=()=>reject(new Error('Could not read the selected file.'));reader.readAsDataURL(selected);});
     await api('PUT',route('/draft/documents/'+encodeURIComponent(item.id.slice('document:'.length))),{file_base64:data,filename:selected.name,content_type:selected.type || 'application/octet-stream'});await refresh();
    });card.append(upload);
   }
   root.append(card);
  }
  for(const snapshot of snapshots){
   const inputs=Array.from(root.querySelectorAll('[data-answer-source]')).filter(n=>n.dataset.answerSource===snapshot.source);
   if(!inputs.length)continue;
   const save=document.createElement('button');save.textContent='Save additional answers';save.onclick=()=>void run(async()=>{
    const answers={};for(const input of inputs){if(!input.reportValidity())return;answers[input.dataset.answerId]=input.value;}
    await api('POST',route('/journey/answers'),{source:snapshot.source,version:snapshot.version,answers});await refresh();
   });root.append(save);
  }
 }
 // The renderer is exported for the local mutation harness; it takes no secrets.
 window.renderKycRequirements=renderRequirements;
 async function run(operation) { if(busy)return;busy=true;document.querySelectorAll('button').forEach(b=>b.disabled=true);message('Connecting securely…');try{await operation();message('Your application has been updated.');}catch(error){message(error.message,true);}finally{busy=false;document.querySelectorAll('button').forEach(b=>b.disabled=false);document.querySelectorAll('input[type=password],input[autocomplete=one-time-code]').forEach(n=>n.value='');} }
 el('choose-new').onclick=()=>select('new');el('choose-existing').onclick=()=>select('existing');
 el('register').onsubmit=e=>{e.preventDefault();const f=new FormData(e.target);void run(async()=>{if(f.get('password')!==f.get('confirm'))throw new Error('The two passwords must match.');const app=await start(f.get('cnic'));if(app.cdc_account_exists){select('existing');throw new Error('You already have an account. Continue with your existing sign-in.');}await job('/identity',{email:f.get('email'),mobile:f.get('mobile')});await job('/password',{password:f.get('password')});pending('registration');});};
 el('sign-in').onsubmit=e=>{e.preventDefault();const f=new FormData(e.target);void run(async()=>{const app=await start(f.get('cnic'));if(!f.get('password')){if(config.sourceApplicationID || app.credential_linked_at){const result=await api('POST',route('/credentials/reuse'),{source_application_id:config.sourceApplicationID || application});if(result.sign_in_job_id)await wait(result.sign_in_job_id);await refresh();return;}throw new Error('Enter your password, or recover your account.');}await job('/steps/identity',{sub_step:'sign_in',password:f.get('password')});await refresh();});};
 el('reuse').onclick=()=>void run(async()=>{const f=new FormData(el('sign-in'));if(!application)await start(f.get('cnic'));const response=await api('POST',route('/credentials/reuse'),{source_application_id:config.sourceApplicationID || el('source-application-id').value || application});if(response.sign_in_job_id)await wait(response.sign_in_job_id);await refresh();});
 el('forgot').onclick=()=>void run(async()=>{await start(new FormData(el('sign-in')).get('cnic'));await job('/forgot-password',{});pending('reset');});
 el('codes').onsubmit=e=>{e.preventDefault();const f=new FormData(e.target);void run(async()=>{if(mode==='reset'){await job('/forgot-password/reset',Object.fromEntries(f));select('existing');}else{if(!f.get('agreed'))throw new Error('Accept the registration agreement to continue.');await job('/otp',{email_otp:f.get('email_otp'),sms_otp:f.get('sms_otp'),agreed:true});select('existing');}await refresh();});};
 el('resend').onclick=()=>void run(()=>job(mode==='reset'?'/forgot-password/resend':'/otp/resend',{}));
 el('bio-check').onclick=()=>void run(async()=>{await job('/steps/identity',{sub_step:'bio_ack'});await refresh();});
 el('issue-date').onsubmit=e=>{e.preventDefault();const f=new FormData(e.target);void run(async()=>{await job('/steps/identity',{sub_step:'issue_date',issue_date:f.get('issue_date')});await refresh();});};
 el('refresh').onclick=()=>void run(refresh);
 el('resume').onclick=()=>void run(async()=>{application=config.applicationID || el('application-id').value.trim();if(!application)throw new Error('Choose an application to continue.');await refresh();});
 if(config.sourceApplicationID){el('source-application-id').value=config.sourceApplicationID;el('reuse').hidden=false;}
 if(config.applicationID){application=config.applicationID;void run(refresh);}
})();

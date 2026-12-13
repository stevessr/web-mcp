const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const script = fs.readFileSync(path.join(__dirname,'../internal/webconsole/assets/app.js'),'utf8');

function runBrowserState(assertions) {
  const nodes = new Map(), pending = [];
  const context = vm.createContext({
    assert, pending, clearInterval() {},
    document: {getElementById(id) {
      if (!nodes.has(id)) nodes.set(id, {addEventListener() {}});
      return nodes.get(id);
    }},
    window: {addEventListener() {}},
    fetch() { return new Promise(resolve => pending.push(resolve)); },
  });
  return vm.runInContext(script + '\n;(async()=>{\n'+assertions+'\n})()',context);
}

test('an older terminal list does not replace a newer one', () => runBrowserState(`
  secret='dummy';
  const older=refresh(), latest=refresh();
  pending[1]({ok:true,json:async()=>({sessions:[]})});
  await latest;
  pending[0]({ok:true,json:async()=>({sessions:[{id:'unexpected'}]})});
  await older;
  assert.equal(cards.size,0);
`));

test('late responses cannot revive a locked controller or lock a new login', () => runBrowserState(`
  secret='dummy';
  const jsonLater=assert.rejects(refresh());
  let finishBody, enteredBody;
  const bodyStarted=new Promise(resolve=>{enteredBody=resolve;});
  pending[0]({ok:true,json:()=>new Promise(resolve=>{finishBody=resolve;enteredBody();})});
  await bodyStarted;
  lock();
  finishBody({sessions:[{id:'unexpected'}]});
  await jsonLater;
  assert.equal(cards.size,0);
  assert.equal(byID('workspace').hidden,true);
  assert.equal(secret,'');

  secret='old';
  const oldAuth=assert.rejects(request('/capabilities'));
  lock();
  secret='new';
  const newAuth=request('/capabilities');
  pending[1]({ok:false,status:401});
  await oldAuth;
  assert.equal(secret,'new');
  pending[2]({ok:true,json:async()=>({terminal:true,vnc:true})});
  assert.equal((await newAuth).terminal,true);
`));

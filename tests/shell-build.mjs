// Build an isolated dashboard with deterministic local modules, without touching production entries.
import { cp, mkdir, symlink, writeFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { execFileSync } from 'node:child_process'
const dir = 'build/shell'
await mkdir(dir + '/web/features', { recursive: true })
for (const name of ['package', 'node_modules']) {
  try {
    await symlink(resolve(name), dir + '/' + name)
  } catch (e) {
    if (e.code !== 'EEXIST') throw e
  }
}
await cp('web', dir + '/web', { recursive: true, filter: (p) => p !== 'web/features' })
await writeFile(
  dir + '/web/features/quality.js',
  `
export function mount(root,ctx){
  root.innerHTML='<input aria-label="test"><output></output>'
  window.qualityContext=ctx
  ctx.refresh(async()=>{
    if(ctx.target==='expired')await ctx.read('quality.summary')
    else if(ctx.target==='caught')await ctx.read('quality.summary').catch(()=>{})
    else root.querySelector('output').textContent=ctx.to-ctx.from
  })
  ctx.signal.onabort=()=>window.aborted=true
  return ()=>window.cleaned=true
}`
)
await writeFile(dir + '/web/features/quality.css', '.quality-test{display:grid}')
await writeFile(
  dir + '/web/features/devices.js',
  `
export function mount(root,ctx){
  window.updateDevices=ctx.updateDevices
  root.textContent=ctx.privacy?'匿名':'PrivatePhone'
  window.deviceCtx=ctx
}`
)
await writeFile(
  dir + '/web/features/analytics.js',
  `
import {multiChart} from '../chart.js'
export function mount(root,ctx){
  if(ctx.target==='ranges'){
    window.reportCtx=ctx
    const input=document.createElement('input'),output=document.createElement('output')
    input.disabled=!ctx.writable
    root.append(input,output)
    let serial=0
    async function load(){
      const id=++serial
      const {from,to}=ctx
      try{
        const {name}=await ctx.read('analytics.report',{from,to,compare:{from:from-(to-from),to:from}})
        if(id===serial&&!ctx.signal.aborted)output.textContent=(ctx.privacy?'匿名':name)+' '+(to-from)
      }catch{if(id===serial&&!ctx.signal.aborted)output.textContent='读取失败'}
    }
    ctx.refresh(load)
    load()
    return ()=>{window.unmounted=true}
  }
  if(ctx.target==='empty')return multiChart(root,{lines:[{key:'d:2',name:'offline',points:[[0,1,0,0,0]]}]})
  return multiChart(root,{lines:[{key:'d:1',name:'<x>',color:'#007aff',points:[[2,4,10,20,2],[5,7,0,0,0],[7,9,5,3,2]]}],events:[{at:4,message:'<evt>'}],metric:'speed',onSelect:key=>window.selected=key})
}`
)
execFileSync(process.execPath, [resolve('tools/build-web.mjs')], { cwd: dir, stdio: 'inherit' })

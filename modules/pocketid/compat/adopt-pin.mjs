// Moves the catalog pin to the newest published derivative that holds another Pocket ID.
//   node modules/pocketid/compat/adopt-pin.mjs [--check]
// Needs `gh` with a token that can read public repositories. Every StackKits release publishes the
// image again, so a newer tag alone is no update: only another upstream version, commit or patch is.
// Prints one JSON line with status current, available (--check) or adopted, and exits 1 without a
// change when the registry or the attestation cannot be verified. Regenerate the catalog afterwards.
import fs from 'node:fs';
import path from 'node:path';
import {execFileSync} from 'node:child_process';
import {createHash} from 'node:crypto';

const args=process.argv.slice(2),fail=code=>{throw Error('pocketid_adoption_'+code);};
if(args.some(arg=>arg!=='--check')||args.length>1)fail('arguments');
const recipe=JSON.parse(fs.readFileSync(path.join(import.meta.dirname,'build-recipe.json')));
const catalog=path.resolve(import.meta.dirname,'../../../foundation/architecture_v2_catalog.cue');
const [host,...rest]=recipe.registry.split('/'),repository=rest.join('/');
const label={version:'org.opencontainers.image.version',source:'org.opencontainers.image.revision',upstream:'io.kombify.pocketid.upstream',patch:'io.kombify.pocketid.patch'};
const manifestTypes='application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json';

let token;
async function registry(resource){
  const response=await fetch(`https://${host}/v2/${repository}/${resource}`,{headers:{Authorization:'Bearer '+token,Accept:manifestTypes},signal:AbortSignal.timeout(60000)});
  if(!response.ok)fail(`registry_${response.status}`);
  return response;
}
async function content(kind,reference){
  const bytes=Buffer.from(await (await registry(kind+'/'+reference)).arrayBuffer()),digest='sha256:'+createHash('sha256').update(bytes).digest('hex');
  if(reference.startsWith('sha256:')&&reference!==digest)fail('registry_digest');
  return {digest,json:JSON.parse(bytes)};
}
async function tags(){
  const found=[];
  for(let next=`tags/list?n=1000`;next;){
    const response=await registry(next);
    found.push(...((await response.json()).tags??[]));
    const last=/<[^>]*[?&]last=([^&>]+)[^>]*>;\s*rel="next"/.exec(response.headers.get('link')??'')?.[1];
    next=last&&`tags/list?n=1000&last=${last}`;
  }
  return found;
}
// Both platforms must carry the same Pocket ID; the labels are those the build recipe wrote.
async function derivative(reference){
  const index=await content('manifests',reference),images=(index.json.manifests??[]).filter(m=>m.platform?.os==='linux');
  if(images.map(m=>m.platform.architecture).sort().join()!=='amd64,arm64')fail('platform_coverage');
  const [first,second]=await Promise.all(images.map(async image=>{
    const manifest=await content('manifests',image.digest),labels=(await content('blobs',manifest.json.config.digest)).json.config?.Labels??{};
    return Object.fromEntries(Object.entries(label).map(([key,name])=>[key,labels[name]]));
  }));
  const core=/^(\d+)\.(\d+)\.(\d+)-kombify-cas\.(\d+)$/.exec(first.version??'')?.slice(1).map(Number);
  if(!core||!/^[a-f0-9]{40}$/.test(first.upstream??'')||!/^[a-f0-9]{64}$/.test(first.patch??'')||JSON.stringify(first)!==JSON.stringify(second))fail('image_identity');
  return {digest:index.digest,core,...first};
}
const compare=(a,b)=>a.map((n,i)=>n-b[i]).find(n=>n!==0)??0;
const release=tag=>new RegExp(`^${recipe.image_tag_prefix}(v(\\d+)\\.(\\d+)\\.(\\d+))-g([a-f0-9]{40})$`).exec(tag);
const numbers=match=>match.slice(2,5).map(Number);

const source=fs.readFileSync(catalog,'utf8');
const pins=[...source.matchAll(/ref:(\s+)"([^"\s]+)"(\s+)digest:(\s+)"(sha256:[a-f0-9]{64})"/g)].filter(m=>m[2].startsWith(recipe.registry+':'+recipe.image_tag_prefix));
if(pins.length!==1)fail('catalog_pin');
const pin=pins[0],pinned=release(pin[2].slice(recipe.registry.length+1));
if(!pinned)fail('catalog_pin');

token=(await (await fetch(`https://${host}/token?service=${host}&scope=repository:${repository}:pull`,{signal:AbortSignal.timeout(60000)})).json()).token??fail('registry_token');
const newest=(await tags()).map(release).filter(Boolean).sort((a,b)=>compare(numbers(b),numbers(a)))[0]??fail('no_publication');
const from=await derivative(pin[5]);
const report=(status,image,ref)=>console.log(JSON.stringify({status,from:{ref:pin[2],digest:pin[5],version:from.version},...(image?{to:{ref,digest:image.digest,version:image.version}}:{})}));
const reference=recipe.registry+':'+newest[0];
const to=compare(numbers(newest),numbers(pinned))>0?await derivative(newest[0]):from;
if(to.version===from.version&&to.upstream===from.upstream&&to.patch===from.patch)report('current');
else{
  if(compare(to.core,from.core)<0)fail('older_pocketid');
  if(to.source!==newest[5])fail('image_identity');
  execFileSync('gh',['attestation','verify',`oci://${recipe.registry}@${to.digest}`,'--repo','kombifyio/StackKits',
    '--signer-workflow','github.com/kombifyio/StackKits/'+recipe.public_workflow,'--signer-digest',to.source,'--source-digest',to.source,
    '--source-ref','refs/tags/'+newest[1],'--deny-self-hosted-runners'],{stdio:['ignore','ignore','inherit'],timeout:120000});
  if(!args.includes('--check')){
    const moved=`ref:${pin[1]}"${reference}"${pin[3]}digest:${pin[4]}"${to.digest}"`;
    fs.writeFileSync(catalog,source.slice(0,pin.index)+moved+source.slice(pin.index+pin[0].length));
  }
  report(args.includes('--check')?'available':'adopted',to,reference);
}

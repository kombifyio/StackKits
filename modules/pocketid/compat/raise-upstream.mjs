// Moves the source of our Pocket ID build to the newest stable upstream version of the same major.
//   node modules/pocketid/compat/raise-upstream.mjs [--check] [--to <version>]
// Prints one JSON line {status, from, to, reason}; README.md "Following upstream" explains each status.
// Exits 1 when the newest version was not taken. Every file is written or none.
// GITHUB_TOKEN is used for the GitHub API only and reaches no child process.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {spawnSync} from 'node:child_process';
import {createHash} from 'node:crypto';

const here=import.meta.dirname,root=path.resolve(here,'../../..');
const upstream='pocket-id/pocket-id';
const notices='THIRD-PARTY-NOTICES.md',noticeTitle='## PocketID membership CAS compatibility derivative';
const deadline=Date.now()+12*60000;
const hash=bytes=>createHash('sha256').update(bytes).digest('hex');
const read=file=>JSON.parse(fs.readFileSync(file,'utf8'));
const json=value=>JSON.stringify(value,null,2)+'\n';

class Stop extends Error{constructor(status,reason){super(reason);this.status=status;}}
const review=reason=>new Stop('needs-review',reason);
/** Upstream decides part of these texts and they end up in a pull request. */
const plain=text=>String(text).replace(/[^\x20-\x7e]+/g,' ').replace(/[`|<>@]/g,"'").trim().slice(0,600);

// Programs may be mise shims, which need the settings of mise.
const childEnv=Object.fromEntries(Object.entries(process.env).filter(([name])=>
  ['PATH','HOME','TMPDIR','XDG_RUNTIME_DIR','DBUS_SESSION_BUS_ADDRESS'].includes(name)||(name.startsWith('MISE_')&&!name.includes('TOKEN'))));
function run(command,args,options={}){
  const started=Date.now();
  const left=deadline-started;if(left<=0)throw new Stop('failed','the time limit is used up');
  const result=spawnSync(command,args,{encoding:'utf8',maxBuffer:64*1024*1024,stdio:['ignore','pipe','pipe'],timeout:left,env:{...childEnv,...options.env},cwd:options.cwd});
  if(result.error)throw new Stop('failed',`${command}: ${result.error.code??result.error.message}`);
  if(options.log)console.error(`${result.status===0?'ok':'FAILED'} ${Math.round((Date.now()-started)/1000)}s ${options.log}`);
  return result;
}
const must=(command,args,options)=>{const result=run(command,args,options);if(result.status!==0)throw new Stop('failed',`${command} ${args[0]}: ${lastLines(result,3)}`);return result.stdout;};
const lastLines=(result,count)=>(result.stderr+'\n'+result.stdout).trim().split('\n').slice(-count).join(' ');

async function download(url,headers={}){
  const response=await fetch(url,{headers,redirect:'error',signal:AbortSignal.timeout(60000)});
  if(!response.ok)throw new Stop('failed',`${new URL(url).host} answers ${response.status}`);
  return Buffer.from(await response.arrayBuffer());
}
const github=async resource=>JSON.parse(await download(`https://api.github.com/repos/${upstream}/${resource}`,{Accept:'application/vnd.github+json',...(process.env.GITHUB_TOKEN?{Authorization:'Bearer '+process.env.GITHUB_TOKEN}:{})}));

const numbers=version=>version.split('.').map(Number);
const compare=(a,b)=>numbers(a).map((n,i)=>n-numbers(b)[i]).find(n=>n!==0)??0;

/** The newest stable version of the same major, and what is only worth a note. */
async function newest(from,wanted){
  const releases=(await github('releases?per_page=100')).filter(release=>!release.draft);
  const parse=release=>/^v(\d+\.\d+\.\d+)(-.+)?$/.exec(release.tag_name);
  const all=releases.map(release=>({parts:parse(release),prerelease:release.prerelease})).filter(release=>release.parts);
  const stable=all.filter(release=>!release.prerelease&&!release.parts[2]).map(release=>release.parts[1]).sort((a,b)=>compare(b,a));
  const major=version=>numbers(version)[0];
  const to=wanted?stable.find(version=>version===wanted):stable.find(version=>major(version)===major(from));
  if(!to||(wanted&&(major(wanted)!==major(from)||compare(wanted,from)<0)))throw new Stop('failed',`upstream has no stable release ${wanted??`of major ${major(from)}`} that can follow ${from}`);
  const nextMajor=stable.find(version=>major(version)>major(from));
  const preview=all.find(release=>(release.prerelease||release.parts[2])&&compare(release.parts[1],stable[0])>0);
  return {to:compare(to,from)>0?to:from,nextMajor,note:[nextMajor&&`the new major ${nextMajor} needs its own change`,preview&&`${preview.parts[0]} is a pre-release`].filter(Boolean).join('; ')};
}

/** One immutable commit archive, checked and unpacked. */
async function archive(work,name,commit,expected){
  const bytes=await download(`https://codeload.github.com/${upstream}/tar.gz/${commit}`);
  if(expected&&hash(bytes)!==expected)throw new Stop('failed',`the archive of ${commit} no longer has its recorded hash`);
  const file=path.join(work,name+'.tar.gz'),directory=path.join(work,name);
  fs.writeFileSync(file,bytes);fs.mkdirSync(directory);
  // Python's data filter rejects traversal and links outside the tree, as in prepare.py.
  must('python3',['-I','-c',`import os,sys,tarfile
with tarfile.open(sys.argv[1],'r:gz') as source:
    if {name.split('/')[0] for name in source.getnames()}!={sys.argv[3]}: raise SystemExit('the archive has another root')
    source.extractall(sys.argv[2],filter='data')`,file,directory,'pocket-id-'+commit]);
  return {file,directory:path.join(directory,'pocket-id-'+commit),sha256:hash(bytes)};
}

/** A private repository for the merge. It knows no configuration, hook, filter or attribute but ours. */
function repository(work){
  const directory=path.join(work,'merge.git'),index=path.join(work,'index');
  const env={GIT_CONFIG_GLOBAL:'/dev/null',GIT_CONFIG_NOSYSTEM:'1',GIT_INDEX_FILE:index};
  must('git',['init','-q','--bare',directory],{env});
  fs.mkdirSync(path.join(directory,'info'),{recursive:true});
  fs.writeFileSync(path.join(directory,'info/attributes'),'* -text -filter -ident -working-tree-encoding diff merge\n');
  const git=(...args)=>run('git',['--git-dir='+directory,'-c','core.quotePath=false','-c','core.hooksPath=/dev/null',...args],{env});
  const ok=(...args)=>{const result=git(...args);if(result.status!==0)throw new Stop('failed',`git ${args[0]}: ${lastLines(result,3)}`);return result.stdout;};
  return {git,ok,tree(source){fs.rmSync(index,{force:true});ok('--work-tree='+source,'add','-A','-f','.');return ok('write-tree').trim();}};
}

/** The base images of upstream's Dockerfile and the file without them, as ours names them by build argument. */
const stages={'frontend-builder':'frontend','backend-builder':'go','':'runtime'};
function baseImages(text){
  const images={};
  const rest=text.replace(/^FROM( --platform=\S+)? (\S+)(?: AS (\S+))?$/gm,(line,platform='',reference,stage='')=>{
    const base=stages[stage];
    if(!base||images[base])throw review(`upstream's Dockerfile has an unknown build stage ${stage||reference}`);
    images[base]=reference;
    return `FROM${platform} \${${base.toUpperCase()}_IMAGE}${stage&&' AS '+stage}`;
  });
  if(Object.keys(images).length!==3)throw review("upstream's Dockerfile no longer has the three known build stages");
  return {images,rest};
}

/** The registries upstream builds from. An image from elsewhere is a person's decision, because it runs here. */
const registries={frontend:/^ghcr\.io\/voidzero-dev(?:\/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)+$/,runtime:/^(?:cgr\.dev\/chainguard|gcr\.io\/distroless)(?:\/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)+$/,go:/^golang$/};
const signIn=new Set(['auth.docker.io','ghcr.io','cgr.dev','gcr.io']);
const indexTypes='application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json';
const repositoryOf=reference=>reference.split('@')[0].replace(/:[^:/]*$/,'');
/** The recipe entry of an image for each platform, read from its registry without an account. */
async function pin(reference){
  const [name,digest]=reference.split('@'),repo=repositoryOf(reference),tag=name.slice(repo.length+1)||'latest',first=repo.split('/')[0];
  const [host,resource]=first.includes('.')?[first,repo.slice(first.length+1)]:['registry-1.docker.io',repo.includes('/')?repo:'library/'+repo];
  if(!/^\w[\w.-]{0,127}$/.test(tag)||(digest!==undefined&&!/^sha256:[a-f0-9]{64}$/.test(digest)))throw review(`upstream names the image ${reference}`);
  const url=`https://${host}/v2/${resource}/manifests/${digest??tag}`;
  const request=token=>fetch(url,{headers:{Accept:indexTypes,...(token?{Authorization:'Bearer '+token}:{})},signal:AbortSignal.timeout(60000)});
  let response=await request();
  if(response.status===401){
    const field=key=>new RegExp(`${key}="([^"]+)"`).exec(response.headers.get('www-authenticate')??'')?.[1]??'';
    const realm=new URL(field('realm'));
    if(realm.protocol!=='https:'||!signIn.has(realm.host))throw review(`${host} asks to sign in at ${realm.host}`);
    const answer=JSON.parse(await download(`${realm}?service=${encodeURIComponent(field('service'))}&scope=${encodeURIComponent(`repository:${resource}:pull`)}`));
    response=await request(answer.token??answer.access_token);
  }
  if(!response.ok)throw new Stop('failed',`${host} answers ${response.status} for ${reference}`);
  const bytes=Buffer.from(await response.arrayBuffer()),index=hash(bytes);
  if(digest&&digest!=='sha256:'+index)throw new Stop('failed',`${reference} has another digest`);
  return platform=>{
    const manifest=(JSON.parse(bytes).manifests??[]).find(entry=>`${entry.platform?.os}/${entry.platform?.architecture}`===platform);
    if(!/^sha256:[a-f0-9]{64}$/.test(manifest?.digest??''))throw review(`${reference} has no image for ${platform}`);
    return {reference:`${name}@${manifest.digest}`,source_index_sha256:index};
  };
}

const migrationsOf=source=>['postgres','sqlite'].map(engine=>fs.readdirSync(path.join(source,'backend/resources/migrations',engine)).map(file=>Number(/^(\d+)_/.exec(file)?.[1])));
const indexes=/\b(?:CREATE|DROP)\s+INDEX\b[^;]*;/gi;
const membershipTables=/\buser_groups_users\b|\bmembership_(?:clock|versions)\b|\bTRIGGER\b|\b(?:DROP|RENAME)\b[^;]*\b(?:users|user_groups)\b/i;

/** Holds the tools of the frontend image between two containers. */
const volume=work=>path.basename(work);

/** The merged source must behave like the reviewed one where a text merge cannot tell. Returns every objection. */
function inspect(work,source,recipe,packages,tags){
  const objections=[];
  const known=read(path.join(here,'membership-writes.json'));
  const differs=(what,is,was)=>{
    const added=is.filter(entry=>!was.includes(entry)),gone=was.filter(entry=>!is.includes(entry));
    // Two equal writes in one function count as two.
    if(added.length||gone.length||is.length!==was.length)objections.push(`${what}: ${[added.length&&'new '+added.join(', '),gone.length&&'gone '+gone.join(', ')].filter(Boolean).join('; ')||'another number of them'}`);
  };
  const migrations=path.join(source,'backend/resources/migrations');
  differs('migrations that touch memberships',fs.readdirSync(migrations,{recursive:true}).filter(file=>file.endsWith('.sql')&&membershipTables.test(fs.readFileSync(path.join(migrations,file),'utf8').replace(indexes,''))),known.migrations);

  const bases=recipe.platforms['linux/'+process.arch.replace('x64','amd64')].bases;
  const container=(log,network,base,options,command)=>run('podman',['run','--rm','--network='+network,'--cap-drop=all','--security-opt=no-new-privileges',
    '--timeout='+Math.max(1,Math.floor((deadline-Date.now())/1000)),...options,bases[base].reference.replace(/^golang:/,'docker.io/library/golang:').replace(/:[^:@]+@/,'@'),...command],{log});
  // Only downloads get a network, and no container gets a credential or this checkout.
  const accepted=(what,...how)=>{
    const result=container(what,'none',...how);
    if(result.status===0)return result;
    // The runner reads lines that start with :: as commands.
    console.error((result.stderr+'\n'+result.stdout).trim().split('\n').slice(-40).map(line=>'| '+line).join('\n'));
    if(Date.now()>=deadline-1000)throw new Stop('failed',`${what}: the time limit is used up`);
    const failed=(result.stdout+'\n'+result.stderr).split('\n').filter(line=>/^\s*--- FAIL|^FAIL\s|\.go:\d+|\.(?:svelte|ts):\d+/.test(line));
    objections.push(`${what} fails: ${(failed.length?failed:[lastLines(result,2)]).slice(0,4).map(line=>line.trim()).join('; ')}`);
  };

  const frontend=path.join(work,'frontend');
  fs.cpSync(source,frontend,{recursive:true,verbatimSymlinks:true});
  const vite=['--userns=keep-id:uid=1000,gid=1000',`--volume=${frontend}:/app`,`--volume=${volume(work)}:/home/vp`,'--env=CI=true','--env=NO_COLOR=1'];
  const installed=container('load the frontend packages','bridge','frontend',vite,['vp','-C','frontend','install','--frozen-lockfile','--ignore-scripts']);
  if(installed.status!==0)throw new Stop('failed','frontend packages: '+lastLines(installed,3));
  accepted('svelte-check','frontend',vite,['vp','-C','frontend','run','check']);

  // The binary embeds the built frontend; the checks of the backend only need a file there.
  fs.mkdirSync(path.join(source,'backend/frontend/dist'),{recursive:true});
  fs.writeFileSync(path.join(source,'backend/frontend/dist/index.html'),'');
  const modules=path.join(work,'modules'),cache=path.join(work,'cache'),tool=path.join(work,'tool');
  for(const directory of [modules,cache,tool])fs.mkdirSync(directory);
  fs.copyFileSync(path.join(here,'inspect-source.go'),path.join(tool,'inspect-source.go'));
  const go=[`--volume=${source}:/source:ro`,`--volume=${tool}:/tool:ro`,`--volume=${modules}:/go`,`--volume=${cache}:/cache`,
    '--env=GOCACHE=/cache','--env=GOTOOLCHAIN=local','--env=CGO_ENABLED=0',`--env=GOFLAGS=-modcacherw -tags=${tags}`,'--workdir=/source/backend'];
  const fetched=container('load the Go modules','bridge','go',go,['go','mod','download']);
  if(fetched.status!==0){
    if(/requires go >= /.test(fetched.stderr))return [...objections,plain(lastLines(fetched,1))];
    throw new Stop('failed','go mod download: '+lastLines(fetched,3));
  }
  if(!accepted('go build','go',go,['go','build','./...']))return objections;
  const inspected=accepted('inspect the source','go',go,['go','run','/tool/inspect-source.go']);
  if(inspected){
    const {writes,settings}=JSON.parse(inspected.stdout);
    differs('writes of memberships',writes.map(write=>`${write.function} ${write.call} (fence: ${write.fence})`),known.writes.map(write=>`${write.function} ${write.call} (fence: ${write.fence})`));
    const strings=(file,name)=>{
      const value=new RegExp(`\\b${name} = (\\[\\]string\\{[^}]*\\}|"[^"]*")`).exec(fs.readFileSync(path.join(root,'internal/pocketid',file),'utf8'))?.[1];
      if(!value)throw new Stop('failed',`internal/pocketid/${file} has no ${name}`);
      return [...value.matchAll(/"([^"]*)"/g)].map(match=>match[1]);
    };
    differs('settings of the administration API',settings.keys,strings('client_config.go','applicationConfigKeys'));
    differs('secret settings',settings.sensitive??[],strings('branding.go','sensitiveApplicationConfigKeys'));
    differs('read-only values of the administration API',settings.added??[],strings('client_config.go','applicationConfigReadOnlyKey'));
  }
  // Upstream's CI tests with this tag as well.
  const unit=`-tags=${tags},unit`;
  accepted('go vet','go',go,['go','vet',unit,'./...']);
  // Last, because only the tests run upstream code.
  const tested=accepted('go test','go',go,['go','test',unit,'-count=1',...packages]);
  const untested=tested?packages.filter(name=>fs.readdirSync(path.join(source,'backend',name)).some(file=>file.endsWith('_test.go'))&&!new RegExp(`^ok\\s+\\S+/backend/${RegExp.escape(name.slice(2))}\\s+[\\d.]+s$`,'m').test(tested.stdout)):[];
  if(untested.length)objections.push(`go test runs no test in ${untested.join(', ')}`);
  return objections;
}

async function raise(work,from,to){
  const recipe=read(path.join(here,'build-recipe.json')),provenance=read(path.join(here,'provenance.json'));
  let tagged=(await github('git/ref/tags/v'+to)).object;
  if(tagged?.type==='tag')tagged=(await github('git/tags/'+tagged.sha)).object;
  const commit=tagged?.type==='commit'?tagged.sha:'';
  if(!/^[a-f0-9]{40}$/.test(commit??''))throw new Stop('failed','GitHub names no commit for v'+to);
  const [before,after]=[await archive(work,'before',provenance.upstreamCommit,provenance.archiveSHA256),await archive(work,'after',commit)];
  if(fs.readFileSync(path.join(after.directory,'.version'),'utf8').trim()!==to)throw review(`the source of v${to} names another version`);

  // Three complete trees: the old upstream, our patch on it, the new upstream.
  const repo=repository(work);
  const base=repo.tree(before.directory),theirs=repo.tree(after.directory);
  must('python3',['-I',path.join(here,'prepare.py'),'--archive',before.file,'--output',path.join(work,'patched')]);
  for(const {path:file} of provenance.files){
    fs.mkdirSync(path.dirname(path.join(before.directory,file)),{recursive:true});
    fs.writeFileSync(path.join(before.directory,file),fs.readFileSync(path.join(work,'patched','pocket-id-'+provenance.upstreamCommit,file)));
  }
  const ours=repo.tree(before.directory);
  const patch=(a,b)=>repo.ok('diff','--no-ext-diff','--no-textconv','--no-renames','--abbrev=7',a,b);
  if(patch(base,ours)!==fs.readFileSync(path.join(here,'membership-cas.patch'),'utf8'))throw new Stop('failed','git does not reproduce the current patch');
  const result=repo.git('merge-tree','--write-tree','--name-only','--no-messages','--merge-base='+base,ours,theirs);
  if(result.status!==0&&result.status!==1)throw new Stop('failed','git merge-tree: '+lastLines(result,3));
  const [merged,...conflicts]=result.stdout.trim().split('\n');

  const dockerfiles=[before.directory,after.directory].map(directory=>baseImages(fs.readFileSync(path.join(directory,'docker/Dockerfile'),'utf8')));
  const files=['ours','base','theirs'].map(name=>path.join(work,'Dockerfile.'+name));
  fs.copyFileSync(path.join(here,'Dockerfile'),files[0]);
  dockerfiles.forEach(({rest},i)=>fs.writeFileSync(files[i+1],rest));
  const dockerfile=run('git',['merge-file','-p',...files],{env:{GIT_CONFIG_GLOBAL:'/dev/null',GIT_CONFIG_NOSYSTEM:'1'}});
  if(dockerfile.status!==0)conflicts.push('docker/Dockerfile');
  if(conflicts.length)throw new Stop('conflict','upstream changed the same lines in '+conflicts.join(', '));

  const changed=repo.ok('diff','--no-renames','--name-status','-z',theirs,merged).split('\0').filter(Boolean);
  const paths=changed.filter((_,i)=>i%2===1);
  if(changed.some((status,i)=>i%2===0&&!/^[AM]$/.test(status)))throw review('the merged patch removes a file or changes its type');
  const content=(tree,file)=>{const found=repo.git('cat-file','blob',`${tree}:${file}`);return found.status===0?found.stdout:'';};
  if(hash(fs.readFileSync(path.join(after.directory,'LICENSE')))!==recipe.license_sha256)throw review('the license of Pocket ID changed');

  const [was,is]=dockerfiles.map(({images})=>images);
  if(!/^golang:\d+\.\d+\.\d+-alpine/.test(is.go))throw review(`upstream builds with ${is.go}, which names no exact Go version`);
  for(const name of Object.keys(is).filter(name=>is[name]!==was[name])){
    if(!registries[name].test(repositoryOf(is[name])))throw review(`upstream builds its ${name} from ${is[name]}`);
    const entry=await pin(is[name]);
    for(const [platform,{bases}] of Object.entries(recipe.platforms))bases[name]=entry(platform);
  }
  const [postgres,sqlite]=migrationsOf(after.directory).map(versions=>Math.max(...versions));
  if(!postgres||postgres!==sqlite)throw review('the migrations of PostgreSQL and SQLite no longer end with the same one');
  if(migrationsOf(after.directory).flat().includes(recipe.migrations.derivative))throw review(`upstream uses our migration number ${recipe.migrations.derivative}`);

  // The new recipe is written beside the old one and must reconstruct the source the release will build.
  const stage=path.join(work,'compat'),text=patch(theirs,merged);
  fs.mkdirSync(stage);
  for(const platform of Object.values(recipe.platforms))platform.qualification='native-build-and-http-postgres-pending';
  Object.assign(recipe,{upstream_version:to,derivative_version:to+'-kombify-cas.1',upstream_commit:commit,archive_sha256:after.sha256,patch_sha256:hash(text),dockerfile_sha256:hash(dockerfile.stdout)});
  recipe.migrations.newest_upstream=postgres;
  Object.assign(provenance,{upstreamTag:'v'+to,upstreamCommit:commit,archiveURL:`https://codeload.github.com/${upstream}/tar.gz/${commit}`,archiveSHA256:after.sha256,patchSHA256:hash(text),
    files:paths.map(file=>({path:file,beforeSHA256:hash(content(theirs,file)),afterSHA256:hash(content(merged,file))})),
    buildInputs:Object.fromEntries(Object.keys(provenance.buildInputs).map(file=>{
      if(!fs.existsSync(path.join(after.directory,file)))throw review(`upstream no longer has the build input ${file}`);
      return [file,hash(fs.readFileSync(path.join(after.directory,file)))];
    }))});
  const old=read(path.join(here,'build-recipe.json'));
  const allNotices=fs.readFileSync(path.join(root,notices),'utf8'),start=allNotices.indexOf(noticeTitle),end=allNotices.indexOf('\n## ',start+1);
  const notice=allNotices.slice(start,end);
  if(start<0||end<0||!notice.includes(old.upstream_commit)||!notice.includes(old.upstream_version))throw review(`${notices} does not name the current version`);
  const compat=path.relative(root,here);
  const output=new Map([
    [`${compat}/membership-cas.patch`,text],[`${compat}/provenance.json`,json(provenance)],[`${compat}/build-recipe.json`,json(recipe)],[`${compat}/Dockerfile`,dockerfile.stdout],
    [notices,allNotices.slice(0,start)+notice.replaceAll(old.upstream_commit,commit).replaceAll(old.upstream_version,to)+allNotices.slice(end)],
  ]);
  const repeated=must('git',['-C',root,'grep','-lF',...[old.upstream_commit,old.archive_sha256,old.patch_sha256,old.derivative_version].flatMap(value=>['-e',value])]).trim().split('\n').filter(file=>!output.has(file));
  if(repeated.length)throw review(`${repeated.join(', ')} repeats a value of build-recipe.json`);
  for(const file of ['membership-cas.patch','provenance.json'])fs.writeFileSync(path.join(stage,file),output.get(`${compat}/${file}`));
  fs.copyFileSync(path.join(here,'prepare.py'),path.join(stage,'prepare.py'));
  const prepared=run('python3',['-I',path.join(stage,'prepare.py'),'--archive',after.file,'--output',path.join(work,'source')]);
  if(prepared.status!==0)throw review('prepare.py does not reconstruct the merged source: '+lastLines(prepared,1));

  const packages=[...new Set(paths.filter(file=>/^backend\/.*\.go$/.test(file)).map(file=>'./'+path.dirname(file.slice('backend/'.length))))];
  const tags=(/-tags "([\w,]*?),?\$\{BUILD_TAGS\}"/.exec(dockerfile.stdout)??[])[1]??'';
  const objections=inspect(work,path.join(work,'source','pocket-id-'+commit),recipe,packages,tags);
  if(objections.length)throw review(objections.join(' / '));
  return output;
}

/** All files or none. */
function publish(output){
  const before=new Map([...output.keys()].map(file=>[file,fs.readFileSync(path.join(root,file))]));
  try{for(const [file,content] of output)fs.writeFileSync(path.join(root,file),content);}
  catch(error){for(const [file,content] of before)fs.writeFileSync(path.join(root,file),content);throw error;}
}

const from=read(path.join(here,'build-recipe.json')).upstream_version;
const report={status:'failed',from,to:from,reason:''};
let work;
try{
  const args=process.argv.slice(2),at=args.indexOf('--to'),wanted=at<0?undefined:args.splice(at,2)[1];
  if(args.some(arg=>arg!=='--check')||args.length>1||(at>=0&&!/^\d+\.\d+\.\d+$/.test(wanted??'')))throw new Stop('failed','usage: raise-upstream.mjs [--check] [--to <version>]');
  const found=await newest(from,wanted);
  Object.assign(report,{to:found.to,reason:found.note,...(found.nextMajor?{nextMajor:found.nextMajor}:{})});
  if(found.to===from)report.status='current';
  else if(args.includes('--check'))report.status='available';
  else{
    work=fs.mkdtempSync(path.join(os.tmpdir(),'pocketid-raise-'));
    publish(await raise(work,from,found.to));
    report.status='raised';
  }
}catch(error){
  report.status=error instanceof Stop?error.status:'failed';
  report.reason=plain(error.message);
  if(!(error instanceof Stop))console.error(error);
}finally{
  if(work){
    spawnSync('podman',['volume','rm','--force',volume(work)],{stdio:'ignore',timeout:30000,env:childEnv});
    fs.rmSync(work,{recursive:true,force:true});
  }
}
console.log(JSON.stringify(report));
process.exitCode=['current','available','raised'].includes(report.status)?0:1;

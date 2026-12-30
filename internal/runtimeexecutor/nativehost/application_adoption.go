package nativehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// This read-only script never loads user code or writes configuration. It
// hashes regular configuration files and records preservation notices for
// custom integrations and external recorder settings without mutating /config.
const adoptionConfigProbe = `import ast,hashlib,ipaddress,json,os,pathlib,re,urllib.parse
p=pathlib.Path('/config')
has_custom=(p/'custom_components').exists()
has_ext_db=False
urls=[]
files=sorted(list(p.rglob('*.yaml'))+[p/'.storage'/n for n in ['core.config','core.config_entries','auth_provider.homeassistant'] if (p/'.storage'/n).exists()])
def steady(raw):
 # Home Assistant renews the access token of an OAuth connection on its own. The
 # refresh token stays in the digest: while it is the same, so is the grant.
 try:
  store=json.loads(raw)
  for e in store['data']['entries']:
   data=e.get('data') if isinstance(e.get('data'),dict) else {}; token=data.get('token')
   if not isinstance(token,dict) or not all(isinstance(v,str) and v for v in (data.get('auth_implementation'),token.get('access_token'),token.get('refresh_token'))) or type(token.get('expires_at')) not in (int,float) or type(token.get('expires_in',0)) not in (int,float): continue
   for k in ('access_token','expires_at','expires_in'): token.pop(k,None)
   e.pop('modified_at',None)
  return json.dumps(store,sort_keys=True).encode()
 except (ValueError,KeyError,TypeError,AttributeError): return raw
h=hashlib.sha256()
for f in files:
 if f.is_symlink() or not f.is_file(): raise RuntimeError('non-regular configuration unsupported')
 if f.stat().st_size>4194304: raise RuntimeError('configuration exceeds bound')
 b=f.read_bytes()
 if f.suffix=='.yaml':
  found=re.findall(rb'(?m)^[^#\n]*db_url\s*:[ \t]*([^\n]*)',b)
  has_ext_db=has_ext_db or bool(found); urls+=[(f.name,u.decode('utf-8','ignore').strip()) for u in found]
 h.update(str(f.relative_to(p)).encode()); h.update(b'\0'); h.update(steady(b) if f.name=='core.config_entries' else b)
a=p/'.storage/auth'
if not a.is_file() or a.is_symlink() or not (p/'configuration.yaml').is_file(): raise RuntimeError('existing initialized configuration required')
auth=json.loads(a.read_bytes())['data']
accounts=json.dumps({'users':auth['users'],'groups':auth['groups']},sort_keys=True,separators=(',',':')).encode()
owners=[u['id'] for u in auth['users'] if u.get('is_owner')]
if len(owners)!=1: raise RuntimeError('unique native owner required')
def small(f,limit=4096):
 return f.read_bytes() if f.is_file() and not f.is_symlink() and f.stat().st_size<=limit else b''
identity=''
try:
 native=json.loads(small(p/'.storage'/'core.uuid'))['data']['uuid']
 if isinstance(native,str) and native: identity='home-assistant-'+hashlib.sha256(native.encode()).hexdigest()[:32]
except (ValueError,KeyError,TypeError): pass
version=small(p/'.HA_VERSION').decode('ascii','ignore').strip()
if not re.fullmatch(r'[0-9A-Za-z][0-9A-Za-z.+-]{0,63}',version): version=''
unreadable=[]
domains=set(); broker='unknown'; radios=set(); owners_of={}
def serial(value):
 if isinstance(value,dict): value=list(value.values())
 if isinstance(value,list): return {d for v in value for d in serial(v)}
 return {value} if isinstance(value,str) and re.fullmatch(r'/dev/(tty(USB|ACM|AMA)[0-9]{1,4}|serial/by-(id|path)/(?!\.{1,2}$)[A-Za-z0-9._:@+-]{1,255})',value) else set()
def locality(host):
 if host=='localhost' or (host in ('core-mosquitto','core-mariadb') and 'SUPERVISOR' in os.environ): return 'same_host'
 try: ip=ipaddress.ip_address(host)
 except ValueError: return 'unknown'
 if ip.is_loopback: return 'same_host'
 if ip.version!=4: return 'unknown'
 try: own=re.findall(r'\|-- (\S+)\n\s+/32 host LOCAL',pathlib.Path('/proc/net/fib_trie').read_text())
 except OSError: return 'unknown'
 return 'same_host' if str(ip) in own else 'other_host'
def located(address):
 try: return locality((urllib.parse.urlsplit(address if '://' in address else '//'+address).hostname or '') if address!='::1' else address)
 except (ValueError,TypeError,AttributeError): return 'unknown'
try:
 entries=[e for e in json.loads((p/'.storage'/'core.config_entries').read_bytes())['data']['entries'] if e.get('source')!='ignore']
 found={e['domain'] for e in entries}
 if len(found)>1000 or not all(re.fullmatch(r'[a-z0-9_]{1,64}',d) for d in found): raise ValueError
 places={located((e.get('data') if isinstance(e.get('data'),dict) else {}).get('broker')) for e in entries if e['domain']=='mqtt'}
 sticks=serial([[e.get('data'),e.get('options')] for e in entries])
 if len(sticks)>64: raise ValueError
 domains=found; radios=sticks; owners_of={e['entry_id']:e['domain'] for e in entries if isinstance(e.get('entry_id'),str)}
 broker='none' if not places else places.pop() if len(places)==1 else 'unknown'
except (OSError,ValueError,KeyError,TypeError,AttributeError): unreadable.append('core.config_entries')
configuration={'integrations':sorted(domains),'mqttBroker':broker}
try:
 main=(p/'configuration.yaml').read_text('utf-8')
 listed=(p/'automations.yaml').read_text('utf-8').splitlines()
 keys=re.findall(r'(?m)^automation\b[^\n]*',main)
 body=[l for l in listed if l.strip() and not l.lstrip().startswith('#')]
 if len(keys)!=1 or not re.fullmatch(r'automation:\s+!include\s+automations\.yaml\s*',keys[0]) or re.search(r'(?m)^\s+packages\s*:',main): raise ValueError
 if body!=['[]'] and not all(l=='-' or l.startswith(('- ',' ')) for l in body): raise ValueError
 configuration['automations']=sum(l.startswith('-') for l in body)
except (OSError,ValueError): unreadable.append('automations.yaml')
if unreadable: configuration['unreadable']=unreadable
# Every installed part one by one. A name a person chose stays here.
items=[]; gaps={}
def stored(name):
 f=p/'.storage'/name
 if f.is_symlink() or not f.is_file() or f.stat().st_size>33554432: raise ValueError
 return json.loads(f.read_bytes())['data']
def word(value,rule): return value if isinstance(value,str) and re.fullmatch(rule,value) else ''
def title(value): return '' if re.search(r'\d+\.\d+\.\d+',str(value)) else word(value,r"[^\W_][\w .,+&()'!-]{0,79}")
def number(value): return word(value,r'[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}')
def add(kind,**fields): items.append({'kind':kind,**{k:v for k,v in fields.items() if v not in ('',None)}})
def entries_in(folder):
 if folder.is_symlink(): raise ValueError
 return sorted(x for x in folder.iterdir() if x.name[0] not in '._') if folder.exists() else []
try: registry=stored('core.device_registry')['devices']
except (OSError,ValueError,KeyError,TypeError): registry=None
counts={}
try:
 for d in registry or []:
  for domain in {owners_of.get(e) for e in d['config_entries']}: counts[domain]=counts.get(domain,0)+1
except (KeyError,TypeError): registry=None
if 'SUPERVISOR' in os.environ:
 try:
  if registry is None: raise ValueError
  native=[(d,str(i[1])) for d in registry for i in d['identifiers'] if i[0]=='hassio']
  if any(d.get('model')=='Home Assistant Supervisor' for d,_ in native): lost=''
  else: native=[]; lost='not_reported'
 except (ValueError,KeyError,TypeError,IndexError,AttributeError): native=[]; lost='not_readable'
 if lost: gaps['addon']=gaps['network_storage']=lost
 for d,slug in native:
  if d.get('model') in ('Home Assistant App','Home Assistant Add-on'):
   origin='official' if slug.startswith('core_') else 'local' if slug.startswith('local_') else 'community'
   own=origin=='local'
   add('addon',id='' if own else word(slug,r'[A-Za-z0-9._-]{1,80}'),name='' if own else title(d.get('name')),version=number(d.get('sw_version')),origin=origin,location='supervisor')
  elif d.get('model')=='Home Assistant Mount':
   detail=word(d.get('model_id'),r'(backup|media|share)/(cifs|nfs|disk)')
   add('network_storage',detail=detail,location='same_host' if detail.endswith('/disk') else 'network' if detail else 'unknown')
hacs=set(); others=[]
try:
 if (p/'custom_components'/'hacs').exists():
  files=[n for n in ('hacs.repositories','hacs.data') if (p/'.storage'/n).exists()]
  if not files: raise ValueError
  known=list(stored('hacs.repositories').values()) if 'hacs.repositories' in files else []
  if not known and 'hacs.data' in files: known=[{**r,'category':c} for c,rs in stored('hacs.data').get('repositories',{}).items() for r in rs]
  packages=[r for r in known if r.get('installed') is True]
  hacs={r.get('domain') for r in packages if r.get('category')=='integration'}
  others=[r for r in packages if r.get('category')!='integration']
except (OSError,ValueError,KeyError,TypeError,AttributeError): hacs=None; others=[]; gaps['community_package']='not_readable'
for r in others: add('community_package',name=title(str(r.get('full_name') or '').split('/')[-1]),version=number(r.get('version_installed')),origin='hacs',location='installation',detail=word(r.get('category'),r'[a-z_]{1,32}'))
try:
 def by_hand(folder,category): return len(entries_in(folder))>sum(r.get('category')==category for r in others)
 if any(x.name!='community' for x in entries_in(p/'www')) or by_hand(p/'www'/'community','plugin') or by_hand(p/'themes','theme'): gaps.setdefault('community_package','manual_not_listed')
except (OSError,ValueError): gaps['community_package']='not_readable'
try:
 for folder in entries_in(p/'custom_components'):
  if not folder.is_dir(): continue
  domain=word(folder.name,r'[a-z0-9_]{1,64}')
  if not domain or folder.is_symlink(): raise ValueError
  try: manifest=json.loads(small(folder/'manifest.json',262144)); manifest=manifest if isinstance(manifest,dict) else {}
  except (OSError,ValueError): manifest={}
  origin='unknown' if hacs is None else 'hacs' if domain in hacs or domain=='hacs' else 'manual'
  add('custom_integration',id=domain,name=title(manifest.get('name')) if origin=='hacs' else '',version=number(manifest.get('version')),origin=origin,location='installation',devices=None if registry is None or 'core.config_entries' in unreadable else counts.get(domain,0))
except (OSError,ValueError):
 items=[i for i in items if i['kind']!='custom_integration']; gaps['custom_integration']='not_readable'
if has_ext_db:
 engines=set(); places=set()
 # A secret counts through its value in secrets.yaml, or not at all.
 settings=[u for n,u in urls if n!='secrets.yaml']; secret={u for n,u in urls if n=='secrets.yaml'}
 for url in sorted({next(iter(secret)) if u.startswith('!secret') and len(secret)==1 else u for u in settings} or secret):
  m=re.match(r'''["']?(mysql|mariadb|postgresql|postgres|mssql|sqlite)(?:\+\w+)?://(?:[^/]*@)?([^:/?#"'\s]*)''',url)
  engines.add({'postgres':'postgresql'}.get(m[1],m[1]) if m else ''); places.add(locality(m[2]) if m and m[2] else 'unknown')
 add('database',detail=engines.pop() if len(engines)==1 else '',location=places.pop() if len(places)==1 else 'unknown')
elif (p/'home-assistant_v2.db').is_file(): add('database',detail='sqlite',location='installation')
else: gaps['database']='not_conclusive'
# What the installed release itself states. Its source files are parsed, never run.
homes={x.resolve() for g in ('usr/src/homeassistant/homeassistant','usr/local/lib/python3*/site-packages/homeassistant','usr/lib/python3*/site-packages/homeassistant','lsiopy/lib/python3*/site-packages/homeassistant') for x in pathlib.Path('/').glob(g) if (x/'const.py').is_file()}
home=homes.pop() if len(homes)==1 else None
class Unstated(Exception): pass
modules={}
def module(at):
 if at in modules: return modules[at]
 f=home.joinpath(*at); package=at if f.is_dir() else at[:-1]
 names={}
 def put(name,value): names[name]=None if name in names else value
 for n in ast.parse(small(f/'__init__.py' if f.is_dir() else f.with_suffix('.py'),4194304)).body:
  if isinstance(n,ast.Import):
   for a in n.names:
    parts=tuple(a.name.split('.'))
    if parts[:1]==('homeassistant',):
     mod=parts[1:]
     sub=home.joinpath(*mod)
     owner=('module',mod) if a.asname or not mod else ('path',mod,mod)
     put(a.asname or parts[0],owner if sub.is_dir() or sub.with_suffix('.py').is_file() else None)
    else: put(a.asname or parts[0],('library',a.name if a.asname else parts[0]))
  elif isinstance(n,ast.ImportFrom):
   parts=tuple((n.module or '').split('.')) if n.module else ()
   if n.level: base=package[:len(package)-n.level+1]+parts
   elif parts[:1]==('homeassistant',): base=parts[1:]
   else: base=None
   for a in n.names:
    if a.name=='*': raise Unstated
    if base is None: put(a.asname or a.name,('library',n.module+'.'+a.name)); continue
    sub=home.joinpath(*base,a.name)
    put(a.asname or a.name,('module',base+(a.name,)) if sub.is_dir() or sub.with_suffix('.py').is_file() else ('name',base,a.name))
  elif isinstance(n,ast.Assign) and len(n.targets)==1 and isinstance(n.targets[0],ast.Name): put(n.targets[0].id,n.value)
  elif isinstance(n,ast.AnnAssign) and isinstance(n.target,ast.Name) and n.value: put(n.target.id,n.value)
  elif isinstance(n,(ast.FunctionDef,ast.AsyncFunctionDef,ast.ClassDef)): put(n.name,n)
  else:
   # A name that other statements may change is not read as a constant.
   for x in ast.walk(n):
    if isinstance(x,ast.Expr): names.update({y.id:None for y in ast.walk(x) if isinstance(y,ast.Name)})
    elif isinstance(x,ast.Name) and isinstance(x.ctx,ast.Store): names[x.id]=None
    elif isinstance(x,(ast.Subscript,ast.Attribute)) and not isinstance(x.ctx,ast.Load): names.update({y.id:None for y in ast.walk(x) if isinstance(y,ast.Name)})
    elif isinstance(x,ast.alias): names[x.asname or x.name.split('.')[0]]=None
    elif isinstance(x,(ast.FunctionDef,ast.AsyncFunctionDef,ast.ClassDef)): names[x.name]=None
 modules[at]=names
 return names
BUILTIN={'str':'text','int':'integer','float':'number','bool':'boolean','dict':'group','list':'list'}
def resolve(at,node,depth=0):
 if depth>24: raise Unstated
 if isinstance(node,tuple): return resolve(node[1],ast.Name(node[2],ast.Load()),depth+1) if node[0]=='name' else (at,node)
 if isinstance(node,ast.Name):
  names=module(at)
  if node.id not in names and node.id in BUILTIN: return at,node
  if names.get(node.id) is None: raise Unstated
  return resolve(at,names[node.id],depth+1)
 if isinstance(node,ast.Attribute):
  _,owner=resolve(at,node.value,depth+1)
  if not isinstance(owner,tuple): raise Unstated
  if owner[0]=='path':
   # A qualified import binds only the path it loaded, never sibling files.
   if node.attr!=owner[1][0]: raise Unstated
   return at,('module',owner[2]) if len(owner[1])==1 else ('path',owner[1][1:],owner[2])
  if owner[0]!='module': raise Unstated
  return resolve(owner[1],ast.Name(node.attr,ast.Load()),depth+1)
 return at,node
def validator(at,node):
 # The name of a call into the schema library, whatever the release calls it.
 if not isinstance(node,ast.Call): return ''
 if isinstance(node.func,ast.Attribute):
  try: _,owner=resolve(at,node.func.value)
  except Unstated: return ''
  return node.func.attr if owner in (('library','voluptuous'),('library','probatio')) else ''
 if isinstance(node.func,ast.Name):
  try: _,owner=resolve(at,node.func)
  except Unstated: return ''
  if isinstance(owner,tuple) and owner[0]=='library' and owner[1].startswith(('voluptuous.','probatio.')): return owner[1].split('.',1)[1]
 return ''
def plain(at,node):
 at,node=resolve(at,node)
 if isinstance(node,ast.UnaryOp) and isinstance(node.op,ast.USub):
  value=plain(at,node.operand)
  if type(value) not in (int,float): raise Unstated
  return -value
 if not isinstance(node,ast.Constant): raise Unstated
 return node.value
def choice(at,nodes):
 found=[plain(at,n) for n in nodes]
 if not found or len(found)>1000 or not all(isinstance(v,str) and re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_+./ -]{0,63}',v) for v in found): raise Unstated
 return {'type':'choice','allowed':sorted(set(found))}
def rule(at,node,depth=0):
 if depth>12: raise Unstated
 at,node=resolve(at,node); call=validator(at,node)
 if call and call!='Schema' and any(k.arg!='msg' for k in node.keywords): raise Unstated
 if isinstance(node,ast.Name): return {'type':BUILTIN[node.id],**({'unproven':'allowed'} if node.id in ('dict','list') else {})}
 if isinstance(node,ast.FunctionDef):
  ret=node.returns.value if isinstance(node.returns,ast.Subscript) and getattr(node.returns.value,'id','') in ('list','dict') else node.returns
  kind=BUILTIN.get(getattr(ret,'id',''))
  if not kind or ret.id in module(at): raise Unstated
  # Only a check that returns both truth values is proven to accept both.
  both={x.value.value for x in ast.walk(node) if isinstance(x,ast.Return) and isinstance(x.value,ast.Constant) and type(x.value.value) is bool}
  return {'type':kind,**({} if kind=='boolean' and len(both)==2 else {'unproven':'allowed'})}
 if isinstance(node,ast.List) or call=='EnsureList': return {'type':'list','unproven':'allowed'}
 if call=='Schema' and (len(node.args)!=1 or not isinstance(resolve(at,node.args[0])[1],ast.Dict)): raise Unstated
 if isinstance(node,ast.Dict) or call=='Schema': return {'type':'group','unproven':'allowed'}
 if call=='Coerce' and len(node.args)==1: return rule(at,node.args[0],depth+1)
 if call=='Any': return choice(at,node.args)
 if call=='In' and node.args:
  at,values=resolve(at,node.args[0])
  if not isinstance(values,(ast.Set,ast.List,ast.Tuple)): raise Unstated
  return choice(at,values.elts)
 if call=='All':
  # The first part states the type. A later one either narrows it in a way
  # that is plain to read, or leaves the allowed values unknown.
  if not node.args: raise Unstated
  whole=rule(at,node.args[0],depth+1)
  for part in node.args[1:]:
   if validator(at,part)=='Range' and whole in ({'type':'integer'},{'type':'number'}) and not part.args:
    try:
     limits={k.arg:plain(at,k.value) for k in part.keywords if k.arg!='msg'}
     if limits and set(limits)<={'min','max'} and all(type(v) in (int,float) and abs(v)<1e15 for v in limits.values()): whole.update(limits); continue
    except Unstated: pass
   try: one=rule(at,part,depth+1)
   except Unstated: one=None
   if one=={'type':whole['type']}: continue
   if one and one['type']=='choice' and whole=={'type':'text'}: whole=one; continue
   kind='text' if whole['type']=='choice' else whole['type']
   if one and one['type']!=kind and not (one['type']=='choice' and kind=='text'): raise Unstated
   whole={'type':kind,'unproven':'allowed'}
  return whole
 raise Unstated
def settings_of(at,node):
 at,node=resolve(at,node); call=validator(at,node)
 if call=='Schema' and len(node.args)==1 and not node.keywords: return settings_of(at,node.args[0])
 if call=='All' and node.args and not node.keywords and all(isinstance(resolve(at,n)[1],ast.FunctionDef) for n in node.args[1:]): return settings_of(at,node.args[0])
 if isinstance(node,ast.Call) and isinstance(node.func,ast.Attribute) and node.func.attr=='extend' and len(node.args)==1 and not node.keywords:
  return {**settings_of(at,node.func.value),**settings_of(at,node.args[0])}
 if not isinstance(node,ast.Dict): raise Unstated
 found={}
 for key,value in zip(node.keys,node.values):
  mark=validator(at,key)
  if key is None or (mark and mark not in ('Optional','Required','Remove')): raise Unstated
  name=plain(at,key.args[0] if mark else key)
  if not isinstance(name,str) or not re.fullmatch(r'[a-z0-9_]{1,64}',name): raise Unstated
  if mark=='Remove': found[name]=None; continue
  try: one=rule(at,value)
  except (Unstated,IndexError,TypeError,AttributeError): one={'unproven':'type'}
  found[name]={'key':name,**one,**({'required':True} if mark=='Required' else {})}
 return found
settings=None; stated=None
try:
 if home is None: raise OSError
 release='.'.join(str(plain(('const',),ast.Name(n,ast.Load()))) for n in ('MAJOR_VERSION','MINOR_VERSION','PATCH_VERSION'))
 if release!=version: gaps['setting']='version_differs' if version else 'not_conclusive'; version=''
 else:
  stated=home
  accepted=[v for _,v in sorted(settings_of(('core_config',),ast.Name('CORE_CONFIG_SCHEMA',ast.Load())).items()) if v]
  if not accepted or len(accepted)>200: raise Unstated
  settings={'version':release,'items':accepted}
except (OSError,SyntaxError,ValueError,RecursionError): gaps['setting']='not_readable'
except (Unstated,IndexError,TypeError,AttributeError): gaps['setting']='not_conclusive'
# A basic setting this installation makes and its release does not list stays an
# open point; the key is not reported, because a person wrote it. This reads
# plain block lines only: anything else at the root or in the section is unproven.
def basic_keys(main):
 keys=set(); seen=inside=False; depth=0
 for l in main.splitlines():
  if not l.strip() or l.lstrip()[0]=='#' or (l.rstrip()=='---' and not seen): continue
  indent=len(l)-len(l.lstrip(' ')); item=re.match(r' *-(\s|$)',l)
  if not indent and not (item and seen and not inside):
   key=re.fullmatch(r'(["\']?)([A-Za-z0-9_-]+)\1([ \t]+[^:#]*?)?[ \t]*:(\s.*)?',l)
   if not key: raise ValueError
   seen=True; inside=key[2]=='homeassistant'; depth=0
   if inside and (key[3] or re.sub(r'(^|\s)#.*','',key[4] or '').strip()): raise ValueError
  elif not seen: raise ValueError
  elif inside:
   if depth and (indent>depth or item): continue
   key=re.fullmatch(r' +(["\']?)([A-Za-z0-9_]+)\1[ \t]*:(\s.*)?',l)
   if not key or key[2]=='packages' or indent<depth: raise ValueError
   depth=indent; keys.add(key[2])
 return keys
if settings:
 try:
  main=small(p/'configuration.yaml',4194304).decode('utf-8')
  if not main or not basic_keys(main)<={v['key'] for v in accepted}: raise ValueError
 except OSError: gaps['setting']='not_readable'
 except ValueError: gaps['setting']='not_conclusive'
# A service outside Home Assistant is one the installed release calls a service.
def outside(domain):
 if domain=='mqtt': return True,''
 own=p/'custom_components'/domain/'manifest.json'
 about=json.loads(small(own if own.exists() else stated/'components'/domain/'manifest.json',262144))
 kind,reach=about.get('integration_type'),str(about.get('iot_class') or '')
 # The release checks its own manifests; one from elsewhere may state neither.
 if kind is None and (reach.startswith(('local_','cloud_')) or (own.exists() and not reach)): raise ValueError
 return kind=='service',reach
if 'core.config_entries' in unreadable: gaps['external_service']='not_readable'
else:
 for e in entries:
  domain=e['domain']; data=e.get('data') if isinstance(e.get('data'),dict) else {}
  address=data.get('broker') if domain=='mqtt' else next((data[k] for k in ('broker','host','url') if data.get(k)),None)
  if domain!='mqtt':
   try: service,reach=outside(domain)
   except (OSError,ValueError,TypeError,AttributeError): gaps['external_service']='not_conclusive'; continue
   if not service: continue
   if address is None and reach in ('calculated','assumed_state'): continue
   if address is None and reach in ('cloud_polling','cloud_push'): add('external_service',id=domain,location='internet'); continue
   if address is None and reach not in ('local_polling','local_push'): gaps['external_service']='not_conclusive'; continue
  add('external_service',id=domain,location=located(address))
 # A service can also be set up in configuration.yaml, where its place is not read.
 try:
  main=(p/'configuration.yaml').read_text('utf-8')
  loaded=re.findall(r'(?m)^["\']?([a-z0-9_]+)["\']?(?:[ \t]+[^:\n]*)?:[ \t]*(!include)?',main)
  if main.startswith('\ufeff') or re.search(r'(?m)^\s+["\']?packages["\']?\s*:|^\s*(?:<<|\{|(?:-\s+)*!include)',main) or any(i and d not in ('automation','script','scene') for d,i in loaded): gaps.setdefault('external_service','not_conclusive')
  listed={e['domain'] for e in entries}|{'homeassistant'}
  for domain in sorted({d for d,_ in loaded}-listed):
   try: service,reach=outside(domain)
   except (OSError,ValueError,TypeError,AttributeError): gaps.setdefault('external_service','not_conclusive'); continue
   if service and reach not in ('calculated','assumed_state'): add('external_service',id=domain,location='internet' if reach.startswith('cloud_') else 'unknown')
  for domain in sorted(set(re.findall(r'(?m)^\s*(?:-\s+)?platform:\s*["\']?([a-z0-9_]+)',main))-listed):
   try:
    service,reach=outside(domain)
    if reach.startswith(('local_','cloud_')) or (service and reach not in ('calculated','assumed_state')): raise ValueError
   except (OSError,ValueError,TypeError,AttributeError): gaps.setdefault('external_service','not_conclusive')
 except (OSError,ValueError): gaps['external_service']='not_readable'
if len(items)>1000: items=[]; gaps={**{k:v for k,v in gaps.items() if k=='setting'},**{k:'not_conclusive' for k in ('community_package','custom_integration','database','external_service')+(('addon','network_storage') if 'SUPERVISOR' in os.environ else ())}}
if configuration['mqttBroker']=='none' and ('external_service' in gaps or any(i['kind']=='external_service' and i.get('id')=='mqtt' for i in items)): configuration['mqttBroker']='unknown'
contents={'items':sorted(items,key=lambda i:json.dumps(i,sort_keys=True))}
if gaps: contents['unproven']=gaps
if settings: contents['settings']=settings
print(json.dumps({'configurationDigest':'sha256:'+h.hexdigest(),'accountsDigest':'sha256:'+hashlib.sha256(accounts).hexdigest(),'ownerRef':owners[0],'hasCustomComponents':has_custom,'hasExternalRecorder':has_ext_db,'identity':identity,'version':version,'configuration':configuration,'devices':sorted(radios),'contents':contents}))`

// Read-only POSIX shell probe for Vaultwarden /data. Checks db.sqlite3 and/or
// config.json as regular non-symlink files and emits only SHA-256 digests.
const vaultwardenDataProbe = `set -eu
[ -d /data ] || exit 1
has_db=0; has_cfg=0
if [ -e /data/db.sqlite3 ]; then
  [ ! -L /data/db.sqlite3 ] && [ -f /data/db.sqlite3 ] || exit 1
  has_db=1
fi
if [ -e /data/config.json ]; then
  [ ! -L /data/config.json ] && [ -f /data/config.json ] || exit 1
  has_cfg=1
fi
[ "$has_db" -eq 1 ] || [ "$has_cfg" -eq 1 ] || exit 1
if [ "$has_cfg" -eq 1 ]; then
  cfg_hash=$(sha256sum /data/config.json | awk '{print $1}')
else
  cfg_hash=$(printf 'vaultwarden:no-config-json' | sha256sum | awk '{print $1}')
fi
if [ "$has_db" -eq 1 ]; then
  acc_hash=$(sha256sum /data/db.sqlite3 | awk '{print $1}')
else
  acc_hash=$cfg_hash
fi
printf '{"configurationDigest":"sha256:%s","accountsDigest":"sha256:%s","ownerRef":"vaultwarden:data"}\n' "$cfg_hash" "$acc_hash"
`

// Read-only POSIX shell probe for Cloudreve /cloudreve/data. Checks initialized
// regular non-symlink data files and emits only SHA-256 digests.
const cloudreveDataProbe = `set -eu
[ -d /cloudreve/data ] || exit 1
has_conf=0; has_db=0; count=0
if [ -e /cloudreve/data/conf.ini ]; then
  [ ! -L /cloudreve/data/conf.ini ] && [ -f /cloudreve/data/conf.ini ] || exit 1
  has_conf=1
fi
if [ -e /cloudreve/data/cloudreve.db ]; then
  [ ! -L /cloudreve/data/cloudreve.db ] && [ -f /cloudreve/data/cloudreve.db ] || exit 1
  has_db=1
fi
cfg_input=""
for f in /cloudreve/data/*; do
  [ -e "$f" ] || continue
  [ ! -L "$f" ] || exit 1
  if [ -f "$f" ]; then
    count=$((count + 1))
    h=$(sha256sum "$f" | awk '{print $1}')
    cfg_input="${cfg_input}$(basename "$f"):${h}
"
  fi
done
[ "$has_conf" -eq 1 ] || [ "$has_db" -eq 1 ] || [ "$count" -gt 0 ] || exit 1
if [ "$has_conf" -eq 1 ]; then
  cfg_hash=$(sha256sum /cloudreve/data/conf.ini | awk '{print $1}')
else
  cfg_hash=$(printf '%s' "$cfg_input" | sha256sum | awk '{print $1}')
fi
if [ "$has_db" -eq 1 ]; then
  acc_hash=$(sha256sum /cloudreve/data/cloudreve.db | awk '{print $1}')
else
  acc_hash=$cfg_hash
fi
printf '{"configurationDigest":"sha256:%s","accountsDigest":"sha256:%s","ownerRef":"cloudreve:data"}\n' "$cfg_hash" "$acc_hash"
`

var (
	admittedSerialDevicePath = regexp.MustCompile(`^/dev/(ttyUSB[0-9]+|ttyACM[0-9]+|ttyAMA[0-9]+|hidraw[0-9]+|serial/by-id/[A-Za-z0-9._:@+-]+|serial/by-path/[A-Za-z0-9._:@+-]+)$`)
	forbiddenDevicePath      = regexp.MustCompile(`^/dev/(sd|nvme|hd|vd|xvd|mmcblk|loop|dm-|md|mem$|kmem$|port$|kmsg$|shm)`)
)

type adoptionDeviceMapping struct {
	PathOnHost        string `json:"PathOnHost"`
	PathInContainer   string `json:"PathInContainer"`
	CgroupPermissions string `json:"CgroupPermissions"`
}

type adoptionContainer struct {
	ID      string `json:"Id"`
	Image   string
	Created string
	Config  struct {
		Image       string
		Labels      map[string]string
		Env         []string
		Entrypoint  []string
		Cmd         []string
		WorkingDir  string
		User        string
		Healthcheck json.RawMessage
	}
	HostConfig struct {
		NetworkMode  string
		Privileged   bool
		Devices      []adoptionDeviceMapping
		Binds        []string
		PortBindings map[string][]struct{ HostIP, HostPort string }
		VolumesFrom  []string
	}
	Mounts []struct {
		Type, Source, Destination, Name string
		RW                              bool
	}
	State struct {
		Running   bool
		StartedAt time.Time
	}
}

type AdoptionObservation struct {
	Source         applicationlifecycle.AdoptionSource
	Endpoint       string
	Running        bool
	StartedAt      time.Time
	NativeOwnerRef string
	// Contents is what the installation consists of. It changes with every
	// add-on update, so it is no part of the source identity.
	Contents *applicationlifecycle.AdoptionContents
}

func InspectApplicationAdoption(ctx context.Context, id string, contract applicationlifecycle.AdoptionContract, withData bool) (AdoptionObservation, error) {
	return inspectApplicationAdoption(ctx, osStandaloneComposeDockerCLI{}, id, contract, withData)
}

// AdoptedContainerGone reports that Docker no longer knows this exact
// container, running or stopped. An unreadable list proves nothing.
func AdoptedContainerGone(ctx context.Context, id string) (bool, error) {
	return adoptedContainerGone(ctx, osStandaloneComposeDockerCLI{}, id)
}

func adoptedContainerGone(ctx context.Context, docker standaloneComposeDockerCLI, id string) (bool, error) {
	if !validStandaloneComposeContainerID(id) {
		return false, errors.New("source_identity_conflict: adopted container identity is invalid")
	}
	raw, err := docker.Run(ctx, []string{"ps", "-aq", "--no-trunc"})
	if err != nil {
		return false, err
	}
	known := strings.Fields(string(raw))
	if slices.ContainsFunc(known, func(other string) bool { return !validStandaloneComposeContainerID(other) }) {
		return false, errors.New("missing_preservation_evidence: container inventory is invalid")
	}
	return !slices.Contains(known, id), nil
}

// readOnlyAdoptionDocker lets an inspection read and nothing else: a container
// can be listed, inspected and asked by one of the fixed probes.
type readOnlyAdoptionDocker struct{ docker standaloneComposeDockerCLI }

func (r readOnlyAdoptionDocker) Run(ctx context.Context, args []string) ([]byte, error) {
	probes := []string{adoptionConfigProbe, vaultwardenDataProbe, cloudreveDataProbe}
	switch {
	case len(args) == 2 && args[0] == "inspect":
	case len(args) > 0 && args[0] == "ps":
	case len(args) == 3 && args[0] == "image" && args[1] == "inspect":
	case len(args) > 2 && args[0] == "exec" && slices.Contains(probes, args[len(args)-1]):
	default:
		return nil, errors.New("unsupported_source: an adoption inspection only reads")
	}
	return r.docker.Run(ctx, args)
}

func inspectApplicationAdoption(ctx context.Context, docker standaloneComposeDockerCLI, id string, contract applicationlifecycle.AdoptionContract, withData bool) (AdoptionObservation, error) {
	docker = readOnlyAdoptionDocker{docker}
	profile, ok := applicationlifecycle.LookupAdoptionProfile(contract.ProfileRef)
	if !validStandaloneComposeContainerID(id) || id != strings.ToLower(id) || !ok {
		return AdoptionObservation{}, errors.New("source_identity_conflict: exact supported container identity is required")
	}
	raw, err := docker.Run(ctx, []string{"inspect", id})
	if err != nil {
		return AdoptionObservation{}, err
	}
	var containers []adoptionContainer
	if json.Unmarshal(raw, &containers) != nil || len(containers) != 1 || containers[0].ID != id {
		return AdoptionObservation{}, errors.New("source_identity_conflict: Docker inspection did not match the approved container")
	}
	c := containers[0]
	if profile.ProfileRef == applicationlifecycle.HomeAssistantAdoptionProfile && supervisorManaged(c) {
		return readSupervisedHomeAssistant(ctx, docker, c, withData)
	}
	if !strings.HasPrefix(c.Image, "sha256:") || c.HostConfig.Privileged || len(c.HostConfig.VolumesFrom) > 0 || len(c.Mounts) != 1 || c.Mounts[0].Destination != profile.DataMount || !c.Mounts[0].RW || (c.Mounts[0].Type != "bind" && c.Mounts[0].Type != "volume") {
		return AdoptionObservation{}, fmt.Errorf("unsupported_source: only one persistent %s mount without privilege or shared mounts is admitted", profile.DataMount)
	}
	var preservedDevices []string
	if len(c.HostConfig.Devices) > 0 {
		if !profile.AllowSerialDevices {
			return AdoptionObservation{}, errors.New("unsupported_source: host device mappings are not admitted for this adoption profile")
		}
		preservedDevices, err = validateAdoptionDevices(c.HostConfig.Devices)
		if err != nil {
			return AdoptionObservation{}, err
		}
	}
	project := c.Config.Labels["com.docker.compose.project"]
	composeService := c.Config.Labels["com.docker.compose.service"]
	sourceOrigin := "docker"
	if project != "" || composeService != "" {
		if !validStandaloneComposeVolumeName(project) || composeService == "" {
			return AdoptionObservation{}, errors.New("unsupported_source: invalid Compose project ownership labels")
		}
		sourceOrigin = "compose"
	}
	all, err := docker.Run(ctx, []string{"ps", "-aq", "--no-trunc"})
	if err != nil {
		return AdoptionObservation{}, err
	}
	for _, otherID := range strings.Fields(string(all)) {
		if otherID == id {
			continue
		}
		if !validStandaloneComposeContainerID(otherID) {
			return AdoptionObservation{}, errors.New("missing_preservation_evidence: container inventory is invalid")
		}
		otherRaw, err := docker.Run(ctx, []string{"inspect", otherID})
		if err != nil {
			return AdoptionObservation{}, err
		}
		var other []adoptionContainer
		if json.Unmarshal(otherRaw, &other) != nil || len(other) != 1 || other[0].ID != otherID {
			return AdoptionObservation{}, errors.New("missing_preservation_evidence: container dependency inventory changed")
		}
		for _, mount := range other[0].Mounts {
			if mount.Source == c.Mounts[0].Source || (mount.Type == "volume" && c.Mounts[0].Type == "volume" && mount.Name == c.Mounts[0].Name) {
				return AdoptionObservation{}, fmt.Errorf("unsupported_source: %s is shared with another container", profile.DataMount)
			}
		}
	}
	image, err := docker.Run(ctx, []string{"image", "inspect", c.Image})
	if err != nil {
		return AdoptionObservation{}, err
	}
	var images []struct {
		ID           string `json:"Id"`
		RepoDigests  []string
		Architecture string
		OS           string
		Config       struct {
			Env              []string
			Entrypoint, Cmd  []string
			WorkingDir, User string
			Healthcheck      json.RawMessage
		}
	}
	if json.Unmarshal(image, &images) != nil || len(images) != 1 || images[0].ID != c.Image || images[0].OS != "linux" || (images[0].Architecture != "amd64" && images[0].Architecture != "arm64") {
		return AdoptionObservation{}, errors.New("unsupported_source: source image architecture is not admitted")
	}
	matchedRepo, observedDigest, versionDrift, ok := matchOfficialAdoptionDigest(images[0].RepoDigests, profile.OfficialImageRepos, contract.ImageRef, contract.ImageDigest)
	if !ok {
		return AdoptionObservation{}, fmt.Errorf("source_identity_conflict: image is not an admitted official %s release with an immutable RepoDigest", profile.DisplayName)
	}
	endpoint := ""
	trusted := images[0].Config
	if !slices.Equal(c.Config.Entrypoint, trusted.Entrypoint) || !slices.Equal(c.Config.Cmd, trusted.Cmd) || c.Config.WorkingDir != trusted.WorkingDir || c.Config.User != trusted.User || string(c.Config.Healthcheck) != string(trusted.Healthcheck) {
		return AdoptionObservation{}, errors.New("unsupported_source: startup execution must match the trusted immutable image")
	}
	if !adoptionEnvAdmitted(profile, c.Config.Env, trusted.Env) {
		return AdoptionObservation{}, errors.New("unsupported_source: startup environment differs from trusted image")
	}
	containerPort, err := resolveAdoptionContainerPort(profile, c.Config.Env)
	if err != nil {
		return AdoptionObservation{}, err
	}
	networkMode := c.HostConfig.NetworkMode
	if networkMode == "host" {
		if !profile.AllowHostNetwork {
			return AdoptionObservation{}, fmt.Errorf("unsupported_source: host networking is not admitted for %s", profile.DisplayName)
		}
		endpoint = "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(containerPort))
	} else {
		if networkMode == "" {
			networkMode = "bridge"
		}
		portKey := fmt.Sprintf("%d/tcp", containerPort)
		ports := c.HostConfig.PortBindings[portKey]
		if len(ports) != 1 {
			return AdoptionObservation{}, fmt.Errorf("unsupported_source: one explicit local %s listener is required", profile.DisplayName)
		}
		port, err := strconv.Atoi(ports[0].HostPort)
		if err != nil || port < 1 || port > 65535 || (ports[0].HostIP != "127.0.0.1" && ports[0].HostIP != "0.0.0.0" && ports[0].HostIP != "") {
			return AdoptionObservation{}, fmt.Errorf("unsupported_source: %s listener is not locally bound", profile.DisplayName)
		}
		endpoint = "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	}
	// Runtime configuration includes environment only inside a one-way digest.
	// Hashed-only keys (such as Vaultwarden ADMIN_TOKEN) are pre-hashed before
	// canonicalization so raw secret values never enter the serialized buffer.
	sanitizedConfig := c.Config
	if len(profile.HashedOnlyEnvKeys) > 0 {
		sanitizedConfig.Env = hashSensitiveAdoptionEnv(profile.HashedOnlyEnvKeys, c.Config.Env)
	}
	runtimeRaw, err := resolvedplan.CanonicalJSON(struct {
		Image, Created string
		Config         any
		HostConfig     any
		Mounts         any
	}{c.Image, c.Created, sanitizedConfig, c.HostConfig, c.Mounts})
	if err != nil {
		return AdoptionObservation{}, err
	}
	h := sha256.Sum256(runtimeRaw)
	source := applicationlifecycle.AdoptionSource{
		ContainerID:      id,
		ImageID:          c.Image,
		ImageDigest:      observedDigest,
		Revision:         "sha256:" + hex.EncodeToString(h[:]),
		ConfigMount:      c.Mounts[0].Type + ":" + c.Mounts[0].Source,
		SourceOrigin:     sourceOrigin,
		NetworkMode:      networkMode,
		PreservedDevices: preservedDevices,
		VersionDrift:     versionDrift,
	}
	if versionDrift {
		source.ObservedImageDigest = observedDigest
	}
	nativeOwnerRef := ""
	var contents *applicationlifecycle.AdoptionContents
	if withData {
		proof, err := readApplicationData(ctx, docker, c, profile.ProfileRef, matchedRepo)
		if err != nil {
			return AdoptionObservation{}, err
		}
		nativeOwnerRef, contents = proof.OwnerRef, proof.Contents
		// Admission above allows only the published Container images with
		// their own environment, which excludes a Supervisor.
		proof.apply(&source, applicationlifecycle.InstallationContainer)
	}
	return AdoptionObservation{Source: source, Endpoint: endpoint, Running: c.State.Running, StartedAt: c.State.StartedAt, NativeOwnerRef: nativeOwnerRef, Contents: contents}, nil
}

// supervisedHomeAssistantImage is the image a Supervisor installs for its
// machine type, on Home Assistant OS and on a supervised installation alike.
var supervisedHomeAssistantImage = regexp.MustCompile(`^(ghcr\.io/home-assistant|homeassistant)/[a-z0-9_-]+-homeassistant$`)

func supervisorManaged(c adoptionContainer) bool {
	return slices.ContainsFunc(c.Config.Env, func(entry string) bool { return strings.HasPrefix(entry, "SUPERVISOR=") })
}

// readSupervisedHomeAssistant reads the installation a Supervisor owns. It
// admits what the in-place profile refuses (privileges, shared folders, all
// devices) because its result can never be adopted, only shown.
func readSupervisedHomeAssistant(ctx context.Context, docker standaloneComposeDockerCLI, c adoptionContainer, withData bool) (AdoptionObservation, error) {
	if !withData {
		return AdoptionObservation{}, errors.New("unsupported_source: Home Assistant managed by a Supervisor can only be read")
	}
	if !strings.HasPrefix(c.Image, "sha256:") {
		return AdoptionObservation{}, errors.New("source_identity_conflict: source image identity is invalid")
	}
	raw, err := docker.Run(ctx, []string{"image", "inspect", c.Image})
	if err != nil {
		return AdoptionObservation{}, err
	}
	var images []struct {
		ID          string `json:"Id"`
		RepoDigests []string
	}
	if json.Unmarshal(raw, &images) != nil || len(images) != 1 || images[0].ID != c.Image {
		return AdoptionObservation{}, errors.New("source_identity_conflict: source image inspection did not match")
	}
	digest := ""
	for _, entry := range images[0].RepoDigests {
		repo, d, _ := strings.Cut(entry, "@")
		if supervisedHomeAssistantImage.MatchString(normalizeOfficialAdoptionRepo(repo)) && strings.HasPrefix(d, "sha256:") && validStandaloneComposeContainerID(strings.TrimPrefix(d, "sha256:")) {
			digest = d
			break
		}
	}
	if digest == "" {
		return AdoptionObservation{}, errors.New("source_identity_conflict: image is not an official Home Assistant release of a Supervisor")
	}
	mount := ""
	for _, m := range c.Mounts {
		if m.Destination == "/config" && m.Type == "bind" && path.IsAbs(m.Source) {
			mount = m.Type + ":" + m.Source
		}
	}
	if mount == "" || c.HostConfig.NetworkMode != "host" {
		return AdoptionObservation{}, errors.New("unsupported_source: container does not have the layout of a Supervisor installation")
	}
	// The Supervisor puts its access token into the environment and renews it.
	// It must not enter the revision, not even as part of a digest.
	config := c.Config
	config.Env = slices.DeleteFunc(slices.Clone(c.Config.Env), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return strings.HasPrefix(key, "SUPERVISOR") || strings.HasPrefix(key, "HASSIO")
	})
	revision, err := resolvedplan.CanonicalJSON(struct {
		Image, Created string
		Config         any
		HostConfig     any
		Mounts         any
	}{c.Image, c.Created, config, c.HostConfig, c.Mounts})
	if err != nil {
		return AdoptionObservation{}, err
	}
	sum := sha256.Sum256(revision)
	source := applicationlifecycle.AdoptionSource{
		ContainerID: c.ID, ImageID: c.Image, ImageDigest: digest, Revision: "sha256:" + hex.EncodeToString(sum[:]),
		ConfigMount: mount, SourceOrigin: applicationlifecycle.InstallationSupervisor, NetworkMode: "host",
	}
	proof, err := readApplicationData(ctx, docker, c, applicationlifecycle.HomeAssistantAdoptionProfile, "")
	if err != nil {
		return AdoptionObservation{}, err
	}
	if proof.Configuration == nil {
		return AdoptionObservation{}, errors.New("missing_preservation_evidence: source configuration proof is invalid")
	}
	proof.apply(&source, applicationlifecycle.InstallationSupervisor)
	// Every device of the host is visible to this container, so only the
	// configuration tells which one it uses. Add-ons keep theirs to themselves.
	source.PreservedDevices = proof.Devices
	source.Unproven = map[string]string{"devices": "addons_not_read"}
	if source.Configuration != nil && slices.Contains(source.Configuration.Unreadable, "core.config_entries") {
		source.Unproven["devices"] = "not_readable"
	}
	return AdoptionObservation{Source: source, Endpoint: "http://127.0.0.1:8123", Running: true, StartedAt: c.State.StartedAt, NativeOwnerRef: proof.OwnerRef, Contents: proof.Contents}, nil
}

// adoptionDataProof is what a fixed probe prints about the data mount.
type adoptionDataProof struct {
	ConfigurationDigest string                                      `json:"configurationDigest"`
	AccountsDigest      string                                      `json:"accountsDigest"`
	OwnerRef            string                                      `json:"ownerRef"`
	HasCustomComponents bool                                        `json:"hasCustomComponents"`
	HasExternalRecorder bool                                        `json:"hasExternalRecorder"`
	Identity            string                                      `json:"identity"`
	Version             string                                      `json:"version"`
	Configuration       *applicationlifecycle.AdoptionConfiguration `json:"configuration"`
	Devices             []string                                    `json:"devices"`
	Contents            *applicationlifecycle.AdoptionContents      `json:"contents"`
}

func readApplicationData(ctx context.Context, docker standaloneComposeDockerCLI, c adoptionContainer, profileRef, matchedRepo string) (adoptionDataProof, error) {
	var proof adoptionDataProof
	if !c.State.Running {
		return proof, errors.New("source_unavailable: existing application must be running for adoption verification")
	}
	data, err := runAdoptionDataProbe(ctx, docker, c.ID, profileRef, matchedRepo)
	if err != nil {
		return proof, errors.New("missing_preservation_evidence: source configuration could not be inspected without changes")
	}
	if json.Unmarshal(data, &proof) != nil || len(proof.ConfigurationDigest) != 71 || len(proof.AccountsDigest) != 71 {
		return proof, errors.New("missing_preservation_evidence: source configuration proof is invalid")
	}
	return proof, nil
}

// apply writes the proof into the source. Only the Home Assistant probe
// reports an installation and its configuration.
func (p adoptionDataProof) apply(source *applicationlifecycle.AdoptionSource, installationType string) {
	source.ConfigurationDigest, source.AccountsDigest = p.ConfigurationDigest, p.AccountsDigest
	source.HasCustomComponents, source.HasExternalRecorder = p.HasCustomComponents, p.HasExternalRecorder
	if p.Configuration == nil {
		return
	}
	source.Instance = &applicationlifecycle.AdoptionInstance{Identity: p.Identity, Version: p.Version, InstallationType: installationType}
	source.Configuration = p.Configuration
	if source.NetworkMode != "host" && source.Configuration.MQTTBroker == "other_host" {
		// Behind a container network the server's own address looks foreign.
		source.Configuration.MQTTBroker = "unknown"
	}
	if source.NetworkMode != "host" && p.Contents != nil {
		for i, item := range p.Contents.Items {
			if item.Location == "other_host" {
				p.Contents.Items[i].Location = "unknown"
			}
		}
	}
}

func runAdoptionDataProbe(ctx context.Context, docker standaloneComposeDockerCLI, id, profileRef, matchedRepo string) ([]byte, error) {
	switch profileRef {
	case applicationlifecycle.HomeAssistantAdoptionProfile:
		data, err := docker.Run(ctx, []string{"exec", id, "/usr/local/bin/python3", "-I", "-S", "-c", adoptionConfigProbe})
		if err != nil && matchedRepo == "lscr.io/linuxserver/homeassistant" {
			data, err = docker.Run(ctx, []string{"exec", id, "/usr/bin/python3", "-I", "-S", "-c", adoptionConfigProbe})
		}
		return data, err
	case applicationlifecycle.VaultwardenAdoptionProfile:
		return docker.Run(ctx, []string{"exec", id, "/bin/sh", "-c", vaultwardenDataProbe})
	case applicationlifecycle.CloudreveAdoptionProfile:
		return docker.Run(ctx, []string{"exec", id, "/bin/sh", "-c", cloudreveDataProbe})
	default:
		return nil, errors.New("unsupported_source: no read-only data probe exists for profile")
	}
}

// ProbeAdoptedApplicationHealth performs a bounded, read-only local HTTP health
// check for adopted applications that verify liveness via an HTTP endpoint
// (such as Vaultwarden /alive or Cloudreve /api/v4/site/ping, /api/v3/site/ping).
func ProbeAdoptedApplicationHealth(ctx context.Context, profileRef, endpoint string) error {
	profile, ok := applicationlifecycle.LookupAdoptionProfile(profileRef)
	if !ok || len(profile.HealthProbePaths) == 0 {
		return errors.New("unsupported_source: no health probe is defined for this adoption profile")
	}
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("adoption health probe refuses HTTP redirects")
		},
	}
	defer client.CloseIdleConnections()

	base := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	var lastErr error
	for _, probePath := range profile.HealthProbePaths {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+probePath, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
		lastErr = fmt.Errorf("probe %s returned HTTP %d", probePath, resp.StatusCode)
	}
	return fmt.Errorf("source_unavailable: %s local health probe failed: %w", profile.DisplayName, lastErr)
}

func validateAdoptionDevices(devices []adoptionDeviceMapping) ([]string, error) {
	if len(devices) == 0 {
		return nil, nil
	}
	preserved := make([]string, 0, len(devices))
	for _, dev := range devices {
		hostPath := strings.TrimSpace(dev.PathOnHost)
		if hostPath == "" || path.Clean(hostPath) != hostPath || forbiddenDevicePath.MatchString(hostPath) || !admittedSerialDevicePath.MatchString(hostPath) {
			return nil, errors.New("unsupported_source: only non-privileged USB/serial radio devices are admitted for in-place adoption")
		}
		containerPath := strings.TrimSpace(dev.PathInContainer)
		if containerPath != "" {
			if path.Clean(containerPath) != containerPath || !strings.HasPrefix(containerPath, "/dev/") || strings.Contains(containerPath, "..") || forbiddenDevicePath.MatchString(containerPath) {
				return nil, errors.New("unsupported_source: container device mapping target is not admitted for in-place adoption")
			}
		}
		preserved = append(preserved, hostPath)
	}
	slices.Sort(preserved)
	return slices.Compact(preserved), nil
}

func normalizeOfficialAdoptionRepo(repo string) string {
	repo = strings.TrimSpace(repo)
	if trimmed, ok := strings.CutPrefix(repo, "docker.io/"); ok {
		return trimmed
	}
	if trimmed, ok := strings.CutPrefix(repo, "index.docker.io/"); ok {
		return trimmed
	}
	return repo
}

func matchOfficialAdoptionDigest(repoDigests []string, admittedRepos []string, contractImageRef, contractDigest string) (repo, digest string, versionDrift, ok bool) {
	admitted := make(map[string]struct{}, len(admittedRepos))
	for _, r := range admittedRepos {
		admitted[normalizeOfficialAdoptionRepo(r)] = struct{}{}
	}
	wantRepo := normalizeOfficialAdoptionRepo(strings.Split(contractImageRef, ":")[0])
	var fallbackRepo, fallbackDigest string
	for _, entry := range repoDigests {
		r, d, hasAt := strings.Cut(entry, "@")
		if !hasAt || !strings.HasPrefix(d, "sha256:") || !validStandaloneComposeContainerID(strings.TrimPrefix(d, "sha256:")) {
			continue
		}
		normRepo := normalizeOfficialAdoptionRepo(r)
		if _, allowed := admitted[normRepo]; !allowed {
			continue
		}
		if normRepo == wantRepo && contractDigest != "" && d == contractDigest {
			return normRepo, d, false, true
		}
		if fallbackDigest == "" {
			fallbackRepo, fallbackDigest = normRepo, d
		}
	}
	if fallbackDigest != "" {
		return fallbackRepo, fallbackDigest, contractDigest != "" && fallbackDigest != contractDigest, true
	}
	return "", "", false, false
}

func adoptionEnvAdmitted(profile applicationlifecycle.AdoptionProfileSpec, sourceEnv, trustedEnv []string) bool {
	allowed := make(map[string]struct{}, len(profile.SafeEnvKeys)+len(profile.HashedOnlyEnvKeys))
	for _, k := range profile.SafeEnvKeys {
		allowed[k] = struct{}{}
	}
	for _, k := range profile.HashedOnlyEnvKeys {
		allowed[k] = struct{}{}
	}
	filteredSource := filterNonAllowedAdoptionEnv(sourceEnv, allowed)
	filteredTrusted := filterNonAllowedAdoptionEnv(trustedEnv, allowed)
	slices.Sort(filteredSource)
	slices.Sort(filteredTrusted)
	return slices.Equal(filteredSource, filteredTrusted)
}

func filterNonAllowedAdoptionEnv(env []string, allowed map[string]struct{}) []string {
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		if key, _, hasEq := strings.Cut(entry, "="); hasEq {
			if _, ok := allowed[key]; ok {
				continue
			}
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func hashSensitiveAdoptionEnv(hashedKeys []string, env []string) []string {
	sensitive := make(map[string]struct{}, len(hashedKeys))
	for _, k := range hashedKeys {
		sensitive[k] = struct{}{}
	}
	out := make([]string, len(env))
	for i, entry := range env {
		if key, val, hasEq := strings.Cut(entry, "="); hasEq {
			if _, ok := sensitive[key]; ok {
				sum := sha256.Sum256([]byte(val))
				out[i] = key + "=sha256:" + hex.EncodeToString(sum[:])
				continue
			}
		}
		out[i] = entry
	}
	return out
}

func resolveAdoptionContainerPort(profile applicationlifecycle.AdoptionProfileSpec, env []string) (int, error) {
	port := profile.DefaultPort
	if profile.PortEnvVar == "" {
		return port, nil
	}
	for _, entry := range env {
		key, val, hasEq := strings.Cut(entry, "=")
		if !hasEq || key != profile.PortEnvVar {
			continue
		}
		val = strings.TrimSpace(val)
		if val == "" {
			continue
		}
		if strings.Contains(val, ":") {
			_, portPart, err := net.SplitHostPort(val)
			if err != nil {
				return 0, fmt.Errorf("unsupported_source: invalid %s listener configuration", profile.PortEnvVar)
			}
			val = portPart
		}
		parsed, err := strconv.Atoi(val)
		if err != nil || parsed < 1 || parsed > 65535 {
			return 0, fmt.Errorf("unsupported_source: invalid %s port value", profile.PortEnvVar)
		}
		return parsed, nil
	}
	return port, nil
}

// AdoptedApplicationNotRunning identifies a terminal pre-dispatch refusal in
// the operation journal. An external start must not revive the same request.
const AdoptedApplicationNotRunning = "application_not_running"

// ControlAdoptedApplication extends the same bounded Docker process boundary
// used by standalone Compose; it never renders, creates or removes a container.
func ControlAdoptedApplication(ctx context.Context, contract applicationlifecycle.AdoptionContract, source applicationlifecycle.AdoptionSource, action string, markDispatch func() error) (AdoptionObservation, error) {
	return controlAdoptedApplication(ctx, osStandaloneComposeDockerCLI{}, contract, source, action, markDispatch)
}

func controlAdoptedApplication(ctx context.Context, docker standaloneComposeDockerCLI, contract applicationlifecycle.AdoptionContract, source applicationlifecycle.AdoptionSource, action string, markDispatch func() error) (AdoptionObservation, error) {
	if action != "start" && action != "stop" && action != "restart" {
		return AdoptionObservation{}, errors.New("unsupported application control action")
	}
	current, err := inspectApplicationAdoption(ctx, docker, source.ContainerID, contract, false)
	if err != nil {
		return AdoptionObservation{}, err
	}
	if current.Source.Revision != source.Revision || current.Source.ImageID != source.ImageID {
		return AdoptionObservation{}, errors.New("stale_revision: adopted runtime configuration changed; replan before control")
	}
	// A native stop may have occurred after the last StackKits receipt.
	// Docker restart would silently start a stopped container.
	if action == "restart" && !current.Running {
		return AdoptionObservation{}, errors.New(AdoptedApplicationNotRunning + ": an adopted container must be running to restart")
	}
	// A refusal during inspection has no uncertain effect to reconcile.
	// Persist the dispatch immediately before the only power command.
	if markDispatch == nil {
		return AdoptionObservation{}, errors.New("application control requires a dispatch journal")
	}
	if err := markDispatch(); err != nil {
		return AdoptionObservation{}, err
	}
	if _, err := docker.Run(ctx, []string{action, source.ContainerID}); err != nil {
		return AdoptionObservation{}, err
	}
	observed, err := inspectApplicationAdoption(ctx, docker, source.ContainerID, contract, false)
	if err != nil {
		return AdoptionObservation{}, err
	}
	if observed.Source.Revision != source.Revision || observed.Running != (action != "stop") {
		return AdoptionObservation{}, fmt.Errorf("application control did not verify expected unchanged runtime and power state")
	}
	return observed, nil
}

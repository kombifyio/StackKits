package nativehost

// marketplaceBootstrapPHP binds Coolify sign-in to the node's own Pocket ID.
// Its accounts are owner-provisioned and passkey-bound, and email
// verification there is an optional SMTP flow, so Coolify must not demand an
// email_verified claim the owner's account does not carry by default. The root
// admin is pre-linked to the owner's signed subject, so no account is ever
// linked by email alone (Coolify keeps that guard for existing accounts).
// OIDC registration and root-team auto-join stay off: any other Pocket ID
// user admitted by the client would otherwise become a root-team member able
// to deploy to server 0, which is root on the node.
const marketplaceBootstrapPHP = `<?php
require '/var/www/html/vendor/autoload.php';
$app=require '/var/www/html/bootstrap/app.php';
$app->make(Illuminate\Contracts\Console\Kernel::class)->bootstrap();
try {
 $phase='input';
 $input=json_decode(stream_get_contents(STDIN),true,32,JSON_THROW_ON_ERROR);
 $phase='issuer-trust';
 if (ini_get('curl.cainfo')!=='/etc/ssl/certs/stackkit-ca-bundle.crt' || ini_get('openssl.cafile')!=='/etc/ssl/certs/stackkit-ca-bundle.crt') {throw new RuntimeException('PHP issuer trust is not loaded');}
 $curl=curl_init(rtrim($input['issuer'],'/').'/.well-known/openid-configuration');
 curl_setopt_array($curl,[CURLOPT_RETURNTRANSFER=>true,CURLOPT_TIMEOUT=>20,CURLOPT_SSL_VERIFYPEER=>true,CURLOPT_SSL_VERIFYHOST=>2]);
 $discovery=curl_exec($curl);$discoveryStatus=curl_getinfo($curl,CURLINFO_HTTP_CODE);curl_close($curl);
 if ($discovery===false || $discoveryStatus!==200 || (json_decode($discovery,true,32,JSON_THROW_ON_ERROR)['issuer']??null)!==$input['issuer']) {throw new RuntimeException('Verified node-local issuer discovery failed');}
 $phase='root-admin';
 $root=App\Models\User::find(0);
 // Only the upstream root seeder, never the development DatabaseSeeder. It
 // echoes its result, which must not reach the JSON answer on stdout.
 if (!$root) { ob_start(); try { Illuminate\Support\Facades\Artisan::call('db:seed',['--class'=>'Database\\Seeders\\RootUserSeeder','--force'=>true]); } finally { ob_end_clean(); } $root=App\Models\User::find(0); }
 if (!$root || $root->email!==$input['ownerEmail'] || !$root->teams()->where('team_id',0)->wherePivot('role','owner')->exists()) { throw new RuntimeException('Root admin bootstrap not established'); }
 $settings=App\Models\InstanceSettings::findOrFail(0);
 if ($settings->is_registration_enabled) {throw new RuntimeException('Public registration remained enabled');}
 $settings->is_auto_update_enabled=false; $settings->is_api_enabled=true; $settings->save();
 $phase='pocketid';
 $oidc=App\Models\OauthSetting::updateOrCreate(['provider'=>'oidc'],[
  'client_id'=>$input['clientId'],'client_secret'=>$input['clientSecret'],'base_url'=>$input['issuer'],
  'redirect_uri'=>$input['origin'].'/auth/oidc/callback','enabled'=>true,'custom_label'=>'Pocket ID',
  'scopes'=>'openid email profile','allow_registration'=>false,'auto_join_root_team'=>false,'require_email_verified'=>false,'use_pkce'=>true]);
 $phase='owner-identity';
 if (!is_string($input['ownerSubject']??null) || $input['ownerSubject']==='') {throw new RuntimeException('Owner subject missing');}
 $ownerIdentity=['provider'=>'oidc','issuer'=>$input['issuer'],'provider_user_id'=>$input['ownerSubject']];
 $identity=App\Models\OauthIdentity::where($ownerIdentity)->first();
 if ($identity && $identity->user_id!==$root->id) {throw new RuntimeException('Owner identity is linked to another account');}
 if (!$identity) {
  if ($root->oauthIdentities()->exists()) {throw new RuntimeException('Root admin is linked to another identity');}
  App\Models\OauthIdentity::create($ownerIdentity+['user_id'=>$root->id,'email'=>$root->email,'raw_claims'=>[]]);
 }
 $phase='access-revocation';
 // Installs before registration was closed may hold household-created
 // accounts in the root team or OIDC identities of other subjects. Revoke
 // their access (team-0 membership, pending team-0 invitations, OIDC
 // identities, API tokens, sessions) and keep the user rows and their
 // resources for the owner's review. The owner re-invites through Coolify.
 $foreignMembers=Illuminate\Support\Facades\DB::table('team_user')->where('team_id',0)->where('user_id','!=',$root->id)->pluck('user_id')->all();
 $foreignIdentityUsers=App\Models\OauthIdentity::where('user_id','!=',$root->id)->pluck('user_id')->all();
 $foreignUsers=array_values(array_unique(array_merge($foreignMembers,$foreignIdentityUsers)));
 $rootInvitations=Illuminate\Support\Facades\DB::table('team_invitations')->where('team_id',0)->count();
 $revoked=['rootTeamMembers'=>count(array_unique($foreignMembers)),'oidcIdentities'=>count($foreignIdentityUsers),'rootTeamInvitations'=>$rootInvitations];
 if ($foreignUsers || $rootInvitations) {
  Illuminate\Support\Facades\DB::transaction(function() use ($root,$foreignUsers) {
   Illuminate\Support\Facades\DB::table('team_invitations')->where('team_id',0)->delete();
   Illuminate\Support\Facades\DB::table('team_user')->where('team_id',0)->where('user_id','!=',$root->id)->delete();
   App\Models\OauthIdentity::where('user_id','!=',$root->id)->delete();
   Illuminate\Support\Facades\DB::table('personal_access_tokens')->where('tokenable_type',App\Models\User::class)->whereIn('tokenable_id',$foreignUsers)->delete();
   if (Illuminate\Support\Facades\Schema::hasTable('sessions')) { Illuminate\Support\Facades\DB::table('sessions')->whereIn('user_id',$foreignUsers)->delete(); }
  });
 }
 if (Illuminate\Support\Facades\DB::table('team_user')->where('team_id',0)->where('user_id','!=',$root->id)->exists() || App\Models\OauthIdentity::where('user_id','!=',$root->id)->exists() || Illuminate\Support\Facades\DB::table('team_invitations')->where('team_id',0)->exists()) {throw new RuntimeException('Foreign root-team access remained');}
 $server=App\Models\Server::findOrFail(0);
 $phase='proxy';
 $server->proxy=['type'=>'NONE','status'=>'exited'];$server->save();
 $proxy=json_decode($server->getRawOriginal('proxy'),true,32,JSON_THROW_ON_ERROR);
 if(($proxy['type']??null)!=='NONE'){throw new RuntimeException('Stored proxy owner differs');}
 $phase='api-token';
 // Least privilege: read, write, deploy and the delete ability Coolify 4.6
 // made separate; root team, no project scope (creating a project needs a
 // team-wide token), no expiry. A held token whose stored grant differs is
 // rolled: the same row keeps its ID, takes the grant and the replacement
 // secret StackKits saved beforehand, and its old secret stops working.
 $abilities=['read','write','deploy','delete'];
 $tokenModel=Laravel\Sanctum\Sanctum::$personalAccessTokenModel;
 $held=$input['existingToken']??'';$roll=$input['rollToken']??'';$rolled=false;
 $wanted=$abilities;sort($wanted);
 if ($held!=='') {
  [$heldId,$heldSecret]=array_pad(explode('|',$held,2),2,'');[$rollId,$rollSecret]=array_pad(explode('|',$roll,2),2,'');
  if ($heldSecret==='' || $rollSecret==='' || $rollId!==$heldId || !ctype_digit($heldId)) {throw new RuntimeException('API token custody is incomplete');}
  $row=$tokenModel::find((int)$heldId);
  if (!$row || $row->name!=='stackkit-node-marketplace' || $row->tokenable_type!==App\Models\User::class || (int)$row->tokenable_id!==$root->id) {throw new RuntimeException('API token custody differs from Coolify');}
  if ($row->paused_at!==null) {throw new RuntimeException('API token is paused in Coolify');}
  $isHeld=hash_equals($row->token,hash('sha256',$heldSecret));$isRolled=hash_equals($row->token,hash('sha256',$rollSecret));
  if (!$isHeld && !$isRolled) {throw new RuntimeException('API token custody differs from Coolify');}
  $grant=$row->abilities??[];sort($grant);
  $differs=$grant!==$wanted || $row->scopes!==null || (int)$row->team_id!==0 || $row->expires_at!==null;
  if ($isRolled) {$token=$roll;}
  if ($differs) {
   $row->forceFill(['abilities'=>$abilities,'scopes'=>null,'team_id'=>0,'expires_at'=>null,'token'=>hash('sha256',$rollSecret),'last_used_at'=>null])->save();
   $token=$roll;$rolled=true;
  } elseif ($isHeld) {$token=$held;}
 } else {
  if ($root->tokens()->where('name','stackkit-node-marketplace')->exists()) {throw new RuntimeException('Uncertain API token issuance; inspect custody');}
  $token=$root->createToken('stackkit-node-marketplace',$abilities,null,0)->plainTextToken;
 }
 $issued=$tokenModel::findToken($token);
 $got=is_array($issued?->abilities)?$issued->abilities:[];sort($got);
 if (!$issued || $issued->name!=='stackkit-node-marketplace' || $issued->tokenable_type!==App\Models\User::class || (int)$issued->tokenable_id!==$root->id || !is_array($issued->abilities) || $issued->scopes!==null || (int)$issued->team_id!==0 || $issued->expires_at!==null || $issued->paused_at!==null || $got!==$wanted) {throw new RuntimeException('API token grant readback differs');}
 $phase='agent-project';
 $agentProjectName=$input['agentProjectName']??'kombify-agent-apps';
 if ($agentProjectName!=='kombify-agent-apps') {throw new RuntimeException('Unexpected agent project name');}
 $agentProjects=App\Models\Project::where('team_id',0)->where('name',$agentProjectName)->get();
 if ($agentProjects->count()>1) {throw new RuntimeException('Ambiguous kombify-agent-apps project');}
 $agentProject=$agentProjects->first();
 if (!$agentProject) {
  $agentProject=App\Models\Project::create(['name'=>$agentProjectName,'description'=>'StackKits governed Layer-3 apps (Dev, Sites Factory, Agent)','team_id'=>0]);
 }
 if (!$agentProject || !is_string($agentProject->uuid) || $agentProject->uuid==='') {throw new RuntimeException('Agent project creation failed');}
 $agentEnv=$agentProject->environments()->where('name','production')->first();
 if (!$agentEnv) {
  $agentEnv=$agentProject->environments()->create(['name'=>'production']);
 }
 if (!$agentEnv || $agentEnv->name!=='production') {throw new RuntimeException('Agent project production environment missing');}
 $phase='agent-api-token';
 // ADR-0054 §3: separate agent token strictly limited to read, write, deploy.
 // NEVER delete, NEVER read:sensitive, NEVER write:sensitive, NEVER root.
 $agentAbilities=['read','write','deploy'];
 $agentHeld=$input['existingAgentToken']??'';$agentRoll=$input['rollAgentToken']??'';$agentRolled=false;
 $agentWanted=$agentAbilities;sort($agentWanted);
 if ($agentHeld!=='') {
  [$aHeldId,$aHeldSecret]=array_pad(explode('|',$agentHeld,2),2,'');[$aRollId,$aRollSecret]=array_pad(explode('|',$agentRoll,2),2,'');
  if ($aHeldSecret==='' || $aRollSecret==='' || $aRollId!==$aHeldId || !ctype_digit($aHeldId)) {throw new RuntimeException('Agent API token custody is incomplete');}
  $aRow=$tokenModel::find((int)$aHeldId);
  if (!$aRow || $aRow->name!=='stackkit-agent-marketplace' || $aRow->tokenable_type!==App\Models\User::class || (int)$aRow->tokenable_id!==$root->id) {throw new RuntimeException('Agent API token custody differs from Coolify');}
  if ($aRow->paused_at!==null) {throw new RuntimeException('Agent API token is paused in Coolify');}
  $aIsHeld=hash_equals($aRow->token,hash('sha256',$aHeldSecret));$aIsRolled=hash_equals($aRow->token,hash('sha256',$aRollSecret));
  if (!$aIsHeld && !$aIsRolled) {throw new RuntimeException('Agent API token custody differs from Coolify');}
  $aGrant=$aRow->abilities??[];sort($aGrant);
  $aDiffers=$aGrant!==$agentWanted || $aRow->scopes!==null || (int)$aRow->team_id!==0 || $aRow->expires_at!==null;
  if ($aIsRolled) {$agentToken=$agentRoll;}
  if ($aDiffers) {
   $aRow->forceFill(['abilities'=>$agentAbilities,'scopes'=>null,'team_id'=>0,'expires_at'=>null,'token'=>hash('sha256',$aRollSecret),'last_used_at'=>null])->save();
   $agentToken=$agentRoll;$agentRolled=true;
  } elseif ($aIsHeld) {$agentToken=$agentHeld;}
 } else {
  if ($root->tokens()->where('name','stackkit-agent-marketplace')->exists()) {throw new RuntimeException('Uncertain agent API token issuance; inspect custody');}
  $agentToken=$root->createToken('stackkit-agent-marketplace',$agentAbilities,null,0)->plainTextToken;
 }
 $agentIssued=$tokenModel::findToken($agentToken);
 $agentGot=is_array($agentIssued?->abilities)?$agentIssued->abilities:[];sort($agentGot);
 if (!$agentIssued || $agentIssued->name!=='stackkit-agent-marketplace' || $agentIssued->tokenable_type!==App\Models\User::class || (int)$agentIssued->tokenable_id!==$root->id || !is_array($agentIssued->abilities) || $agentIssued->scopes!==null || (int)$agentIssued->team_id!==0 || $agentIssued->expires_at!==null || $agentIssued->paused_at!==null || $agentGot!==$agentWanted) {throw new RuntimeException('Agent API token grant readback differs');}
 $phase='observation';
 echo json_encode(['token'=>$token,'agentToken'=>$agentToken,'observation'=>['revokedForeignAccess'=>$revoked,'rootAdmin'=>true,'registrationClosed'=>!$settings->is_registration_enabled,'autoUpdateDisabled'=>!$settings->is_auto_update_enabled,'serverId'=>$server->uuid,'proxy'=>$proxy['type'],'apiTokenAbilities'=>$abilities,'apiTokenTeamWide'=>$issued->scopes===null,'apiTokenRolled'=>$rolled,'agentProjectUuid'=>$agentProject->uuid,'agentProjectName'=>$agentProject->name,'agentEnvironmentName'=>$agentEnv->name,'agentTokenAbilities'=>$agentAbilities,'agentTokenRolled'=>$agentRolled]],JSON_THROW_ON_ERROR);
} catch (Throwable $e) {fwrite(STDERR,"Marketplace bootstrap postcondition failed: ".$phase." (".get_class($e).")\n");exit(1);}
`

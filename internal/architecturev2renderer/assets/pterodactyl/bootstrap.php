<?php
declare(strict_types=1);

require '/app/vendor/autoload.php';
$app = require '/app/bootstrap/app.php';
$app->make(Illuminate\Contracts\Console\Kernel::class)->bootstrap();

use Illuminate\Http\UploadedFile;
use Illuminate\Support\Facades\Schema;
use Pterodactyl\Models\Allocation;
use Pterodactyl\Models\ApiKey;
use Pterodactyl\Models\Egg;
use Pterodactyl\Models\Location;
use Pterodactyl\Models\Node;
use Pterodactyl\Models\User;
use Symfony\Component\Yaml\Yaml;

function envOrFail(string $name): string {
    $value = getenv($name);
    if ($value === false || $value === '') {
        fwrite(STDERR, "missing required environment {$name}\n");
        exit(2);
    }
    return $value;
}

$deadline = time() + 900;
while (true) {
    try {
        if (Schema::hasTable('api_keys') && Schema::hasTable('settings') && Egg::query()->count() > 0) {
            break;
        }
    } catch (Throwable $e) {
    }
    if (time() > $deadline) {
        fwrite(STDERR, "Panel database was not migrated and seeded in time\n");
        exit(3);
    }
    sleep(3);
}

$email = envOrFail('STACKKIT_OWNER_EMAIL');
$routeHost = envOrFail('STACKKIT_ROUTE_HOST');
$origin = envOrFail('STACKKIT_PANEL_ORIGIN');
$dataHost = rtrim(envOrFail('STACKKIT_GAME_DATA_HOST_PATH'), '/');

$user = User::query()->where('email', $email)->first();
if ($user === null) {
    $user = app(Pterodactyl\Services\Users\UserCreationService::class)->handle([
        'email' => $email, 'username' => 'owner', 'name_first' => 'Home', 'name_last' => 'Owner',
        'password' => envOrFail('STACKKIT_OWNER_PASSWORD'), 'root_admin' => true,
    ]);
}

$location = Location::query()->firstOrCreate(['short' => 'home'], ['long' => 'StackKits game node']);

$memoryMb = 4096;
foreach (file('/proc/meminfo') ?: [] as $line) {
    if (preg_match('/^MemTotal:\s+(\d+)\s+kB/', $line, $m)) {
        // The platform (Panel, database, cache, Wings) and the Basement core
        // keep 3 GB; the rest is game memory the Panel may allocate.
        $memoryMb = max(2048, intdiv((int) $m[1], 1024) - 3072);
    }
}
$diskMb = max(10240, (int) floor(((float) disk_total_space('/stackkit/game-data')) / 1048576 * 0.8));

$nodeAttributes = [
    'name' => 'stackkit-node', 'description' => 'StackKits game node', 'location_id' => $location->id,
    'fqdn' => $routeHost, 'scheme' => 'https', 'behind_proxy' => true, 'public' => false,
    'memory' => $memoryMb, 'memory_overallocate' => 0, 'disk' => $diskMb, 'disk_overallocate' => 0,
    'upload_size' => 100, 'daemonListen' => 443, 'daemonSFTP' => 2022,
    'daemonBase' => $dataHost . '/volumes', 'maintenance_mode' => false,
];
$node = Node::query()->where('name', 'stackkit-node')->first();
if ($node === null) {
    $node = app(Pterodactyl\Services\Nodes\NodeCreationService::class)->handle($nodeAttributes);
} else {
    $node->forceFill(['fqdn' => $routeHost, 'scheme' => 'https', 'behind_proxy' => true, 'daemonListen' => 443,
        'daemonBase' => $dataHost . '/volumes', 'memory' => $memoryMb, 'disk' => $diskMb])->save();
}

$ensureKey = function (string $material, string $prefix, int $type, array $permissions) use ($user): void {
    if (strlen($material) < 43) {
        fwrite(STDERR, "API key material is too short\n");
        exit(4);
    }
    $identifier = $prefix . substr($material, 0, 11);
    $token = substr($material, 11, 32);
    $key = ApiKey::query()->where('identifier', $identifier)->first();
    if ($key === null) {
        $key = new ApiKey();
        $key->forceFill(array_merge([
            'user_id' => $user->id, 'key_type' => $type, 'identifier' => $identifier,
            'token' => encrypt($token), 'memo' => 'StackKits custody', 'allowed_ips' => [],
        ], $permissions))->save();
    }
};
$full = ['r_servers' => 3, 'r_nodes' => 3, 'r_allocations' => 3, 'r_users' => 3, 'r_locations' => 3,
    'r_nests' => 3, 'r_eggs' => 3, 'r_database_hosts' => 3, 'r_server_databases' => 3];
$ensureKey(envOrFail('STACKKIT_APPLICATION_API_KEY'), 'ptla_', ApiKey::TYPE_APPLICATION, $full);
$ensureKey(envOrFail('STACKKIT_CLIENT_API_KEY'), 'ptlc_', ApiKey::TYPE_ACCOUNT, []);

// Minecraft Bedrock and Java, Terraria, and Valheim (game plus query port).
$ports = ['19132', '25565', '25566', '25567', '25568', '25569', '25570', '7777', '2456', '2457'];
$existing = Allocation::query()->where('node_id', $node->id)->pluck('port')->map(fn ($p) => (string) $p)->all();
$missing = array_values(array_diff($ports, $existing));
if ($missing !== []) {
    app(Pterodactyl\Services\Allocations\AssignmentService::class)->handle($node, ['allocation_ip' => '0.0.0.0', 'allocation_ports' => $missing]);
}

foreach (glob('/stackkit/eggs/*.json') ?: [] as $eggFile) {
    $definition = json_decode((string) file_get_contents($eggFile), true);
    if (Egg::query()->where('name', $definition['name'])->exists()) {
        continue;
    }
    $nestName = ['Vanilla Bedrock' => 'Minecraft', 'Terraria Vanilla' => 'Terraria', 'Valheim' => 'Valheim'][$definition['name']] ?? null;
    if ($nestName === null) {
        fwrite(STDERR, "stackkit: Egg {$definition['name']} has no curated nest\n");
        exit(1);
    }
    $nest = Pterodactyl\Models\Nest::query()->where('name', $nestName)->first()
        ?? app(Pterodactyl\Services\Nests\NestCreationService::class)->handle(['name' => $nestName, 'description' => 'Curated by StackKits'], 'stackkits@kombify.io');
    app(Pterodactyl\Services\Eggs\Sharing\EggImporterService::class)
        ->handle(new UploadedFile($eggFile, basename($eggFile), 'application/json', null, true), $nest->id);
}

$config = Yaml::parse($node->fresh()->getYamlConfiguration());
$config['remote'] = 'http://panel';
$config['allowed_origins'] = [$origin];
$config['api']['host'] = '0.0.0.0';
$config['api']['port'] = 8080;
$config['api']['ssl']['enabled'] = false;
$config['system']['root_directory'] = $dataHost;
$config['system']['data'] = $dataHost . '/volumes';
$config['system']['archive_directory'] = $dataHost . '/archives';
$config['system']['backup_directory'] = $dataHost . '/backups';
$config['system']['tmp_directory'] = $dataHost . '/tmp';
$config['system']['log_directory'] = '/var/log/pterodactyl';
$config['system']['passwd']['enable'] = true;
$config['system']['passwd']['directory'] = $dataHost . '/passwd';
$config['system']['machine_id']['enabled'] = true;
$config['system']['machine_id']['directory'] = $dataHost . '/machine-id';
$config['docker']['network']['name'] = 'stackkit_game_nw';
$config['docker']['network']['network_mode'] = 'stackkit_game_nw';
$config['docker']['network']['interface'] = '10.213.0.1';
$config['docker']['network']['interfaces']['v4'] = ['subnet' => '10.213.0.0/24', 'gateway' => '10.213.0.1'];
$config['docker']['network']['interfaces']['v6'] = ['subnet' => 'fdba:17c8:6c94::/64', 'gateway' => 'fdba:17c8:6c94::1011'];
file_put_contents('/stackkit/game-data/config.yml', Yaml::dump($config, 8, 2, Yaml::DUMP_EMPTY_ARRAY_AS_SEQUENCE));
chmod('/stackkit/game-data/config.yml', 0600);
fwrite(STDOUT, "Pterodactyl bootstrap converged\n");

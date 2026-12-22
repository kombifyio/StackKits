<?php
declare(strict_types=1);

require '/var/www/html/vendor/autoload.php';
$app = require '/var/www/html/bootstrap/app.php';
$app->make(Illuminate\Contracts\Console\Kernel::class)->bootstrap();

use App\Enums\EggFormat;
use App\Models\Allocation;
use App\Models\ApiKey;
use App\Models\Egg;
use App\Models\Node;
use App\Models\User;
use Symfony\Component\Yaml\Yaml;

function envOrFail(string $name): string {
    $value = getenv($name);
    if ($value === false || $value === '') {
        fwrite(STDERR, "missing required environment {$name}\n");
        exit(2);
    }
    return $value;
}

// The Panel migrates at its own start; converge only once no migration is
// pending, so the bootstrap never writes into a half-migrated schema.
$deadline = time() + 900;
while (true) {
    try {
        $migrator = app('migrator');
        if ($migrator->repositoryExists()) {
            $paths = array_merge([database_path('migrations')], $migrator->paths());
            $pending = array_diff(array_keys($migrator->getMigrationFiles($paths)), $migrator->getRepository()->getRan());
            if ($pending === []) {
                break;
            }
        }
    } catch (Throwable $e) {
    }
    if (time() > $deadline) {
        fwrite(STDERR, "Panel database was not migrated in time\n");
        exit(3);
    }
    sleep(3);
}

try {

$email = envOrFail('STACKKIT_OWNER_EMAIL');
$routeHost = envOrFail('STACKKIT_ROUTE_HOST');
$origin = envOrFail('STACKKIT_PANEL_ORIGIN');
$dataHost = rtrim(envOrFail('STACKKIT_GAME_DATA_HOST_PATH'), '/');

$user = User::query()->where('email', $email)->first();
if ($user === null) {
    $user = app(App\Services\Users\UserCreationService::class)->handle([
        'email' => $email, 'username' => 'owner', 'password' => envOrFail('STACKKIT_OWNER_PASSWORD'), 'root_admin' => true,
    ]);
}

$memoryMb = 4096;
foreach (file('/proc/meminfo') ?: [] as $line) {
    if (preg_match('/^MemTotal:\s+(\d+)\s+kB/', $line, $m)) {
        // The platform (Panel, Wings) and the Basement core keep 3 GB.
        $memoryMb = max(2048, intdiv((int) $m[1], 1024) - 3072);
    }
}
$diskMb = max(10240, (int) floor(((float) disk_total_space('/stackkit/game-data')) / 1048576 * 0.8));

// The browser and the Panel both reach the node on the Panel origin; the
// Panel's own Caddy forwards the node paths to Wings (ADR-0043).
$nodeAttributes = [
    'name' => 'stackkit-node', 'description' => 'StackKits game node', 'public' => false,
    'fqdn' => $routeHost, 'scheme' => 'https', 'behind_proxy' => true,
    'memory' => $memoryMb, 'memory_overallocate' => 0, 'disk' => $diskMb, 'disk_overallocate' => 0,
    'cpu' => 0, 'cpu_overallocate' => 0, 'upload_size' => 100,
    'daemon_listen' => 8080, 'daemon_connect' => 443, 'daemon_sftp' => 2022,
    'daemon_base' => $dataHost . '/volumes', 'maintenance_mode' => false,
];
$node = Node::query()->where('name', 'stackkit-node')->first();
if ($node === null) {
    $node = Node::query()->create($nodeAttributes);
} else {
    $node->forceFill($nodeAttributes)->save();
}

$ensureKey = function (string $material, int $type, array $permissions) use ($user): void {
    if (strlen($material) < 43) {
        fwrite(STDERR, "API key material is too short\n");
        exit(4);
    }
    $identifier = ApiKey::getPrefixForType($type) . substr($material, 0, 11);
    $key = ApiKey::query()->where('identifier', $identifier)->first();
    if ($key === null) {
        $key = new ApiKey();
        $key->forceFill([
            'user_id' => $user->id, 'key_type' => $type, 'identifier' => $identifier,
            'token' => substr($material, 11, 32), 'memo' => 'StackKits custody', 'allowed_ips' => [],
            'permissions' => $permissions,
        ])->save();
    }
};
$full = [];
foreach (['server', 'node', 'allocation', 'user', 'egg', 'database_host', 'server_database', 'mount'] as $resource) {
    $full[$resource] = 3;
}
$ensureKey(envOrFail('STACKKIT_APPLICATION_API_KEY'), ApiKey::TYPE_APPLICATION, $full);
$ensureKey(envOrFail('STACKKIT_CLIENT_API_KEY'), ApiKey::TYPE_ACCOUNT, []);

// Minecraft Bedrock and Java, Terraria, and Valheim (game plus query port).
$ports = ['19132', '25565', '25566', '25567', '25568', '25569', '25570', '7777', '2456', '2457'];
$existing = Allocation::query()->where('node_id', $node->id)->pluck('port')->map(fn ($p) => (string) $p)->all();
$missing = array_values(array_diff($ports, $existing));
if ($missing !== []) {
    app(App\Services\Allocations\AssignmentService::class)->handle($node, ['allocation_ip' => '0.0.0.0', 'allocation_ports' => $missing]);
}

foreach (glob('/stackkit/eggs/*.json') ?: [] as $eggFile) {
    $definition = json_decode((string) file_get_contents($eggFile), true);
    if (Egg::query()->where('name', $definition['name'])->exists()) {
        continue;
    }
    app(App\Services\Eggs\Sharing\EggImporterService::class)->fromContent((string) file_get_contents($eggFile), EggFormat::JSON);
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
$config['system']['log_directory'] = '/var/log/pelican';
$config['system']['user']['passwd'] = ['enable' => true, 'directory' => $dataHost . '/passwd'];
$config['system']['machine_id']['enable'] = true;
$config['system']['machine_id']['directory'] = $dataHost . '/machine-id';
$config['docker']['network']['name'] = 'sk_game_nw';
$config['docker']['network']['network_mode'] = 'sk_game_nw';
$config['docker']['network']['interface'] = '10.213.0.1';
$config['docker']['network']['interfaces']['v4'] = ['subnet' => '10.213.0.0/24', 'gateway' => '10.213.0.1'];
$config['docker']['network']['interfaces']['v6'] = ['subnet' => 'fdba:17c8:6c94::/64', 'gateway' => 'fdba:17c8:6c94::1011'];
file_put_contents('/stackkit/game-data/config.yml', Yaml::dump($config, 8, 2, Yaml::DUMP_EMPTY_ARRAY_AS_SEQUENCE));
chmod('/stackkit/game-data/config.yml', 0600);
} catch (Throwable $e) {
    // Laravel's console handler would report and still exit 0.
    fwrite(STDERR, "stackkit: Pelican bootstrap failed: " . $e->getMessage() . "\n");
    exit(1);
}
fwrite(STDOUT, "Pelican bootstrap converged\n");

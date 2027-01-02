// Passbolt's first administrator for the Owner of the home, and the one-time link
// that opens it. Run inside the running container with {"email", "first", "last",
// "look"} on the input; with "look" it changes nothing. It answers {"exists"} and
// the link, or why it keeps out of this container. Passbolt's own command makes the
// account only once and prints its link into the terminal, so this takes the same
// steps through Passbolt's own classes.
$asked = json_decode(stream_get_contents(STDIN), true, 4, JSON_THROW_ON_ERROR);
$root = '/usr/share/php/passbolt';
require $root . '/vendor/autoload.php';
include '/etc/passbolt/bootstrap.php';
chdir($root);
$app = new App\Application('/etc/passbolt');
$app->bootstrap();
$app->pluginBootstrap();
$answer = function (array $answer): void {
    echo json_encode($answer, JSON_THROW_ON_ERROR);
    exit(0);
};
// The steps below are checked with this version alone. With another one nothing
// is read or written.
if (Cake\Core\Configure::read('passbolt.version') !== '5.19.0') {
    $answer(['withheld' => 'version']);
}
// A container from before this change writes opened addresses into its logs. Its
// enabled sites must hold these two log settings and no other.
$sites = glob('/etc/nginx/sites-enabled/*') ?: [];
foreach ($sites ?: [''] as $site) {
    $web = is_readable($site) ? file_get_contents($site) : false;
    if ($web === false) {
        $answer(['withheld' => 'unreadable']);
    }
    preg_match_all('/\b(?:access|error)_log\s[^;]*;/', preg_replace('/#.*/', '', $web), $logs);
    sort($logs[0]);
    if ($logs[0] !== ['access_log off;', 'error_log /dev/null crit;']) {
        $answer(['withheld' => 'log']);
    }
}
$locator = Cake\ORM\TableRegistry::getTableLocator();
$users = $locator->get('Users');
if (empty($asked['look'])) {
    // Two requests at once take turns. The lock ends with this connection.
    $locked = $users->getConnection()->execute("SELECT GET_LOCK('stackkit-first-account', 10)")->fetchColumn(0);
    if ((int)$locked !== 1) {
        exit(1);
    }
}
// Whoever was ever a user here, deleted ones included, ends the offer: a taken-away
// role leaves no other mark. Passbolt makes no user of its own. The one exception is
// the Owner's own administrator account that nobody opened yet.
$admin = $locator->get('Roles')->getIdByName('admin');
$all = $users->find()->limit(2)->all()->toList();
$user = $all[0] ?? null;
if (
    $user !== null && (count($all) > 1 || $user->role_id !== $admin || $user->active || $user->deleted
        || $user->disabled !== null || mb_strtolower($user->username) !== mb_strtolower($asked['email']))
) {
    $answer(['exists' => true]);
}
if (!empty($asked['look'])) {
    $answer(['exists' => false]);
}
$source = App\Model\Dto\RegistrationOriginDto::SOURCE_CLI;
if ($user === null) {
    // Passbolt would put the link into a mail as well.
    $events = Cake\Event\EventManager::instance();
    foreach ([$users::AFTER_REGISTER_SUCCESS_EVENT_NAME, $users::AFTER_SELF_REGISTER_SUCCESS_EVENT_NAME] as $event) {
        foreach ($events->listeners($event) as $listener) {
            $events->off($event, $listener['callable']);
        }
    }
    $user = $users->register(
        ['username' => $asked['email'], 'role_id' => $admin, 'profile' => ['first_name' => $asked['first'], 'last_name' => $asked['last']]],
        $source,
        new App\Utility\UserAccessControl('admin')
    );
}
// Only the newest link works.
$tokens = $locator->get('AuthenticationTokens');
$tokens->updateAll(['active' => false], ['user_id' => $user->id, 'type' => 'register', 'active' => true]);
$token = $tokens->generate($user->id, 'register', null, App\Model\Dto\RegistrationOriginDto::buildTokenData($source));
$answer(['exists' => false, 'link' => Cake\Routing\Router::url('/setup/start/' . $user->id . '/' . $token->token, true)]);

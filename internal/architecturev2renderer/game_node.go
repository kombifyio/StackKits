package architecturev2renderer

// GameDataTarget is where Wings and its configuration writer see the game
// data volume; the executor additionally mounts it at its own host path.
const GameDataTarget = "/stackkit/game-data"

// GameDataHostPathEnv names the host path of Wings' data volume, which the
// executor exports to the components that write Wings' configuration.
const GameDataHostPathEnv = "STACKKIT_GAME_DATA_HOST_PATH"

// GameNodeModule is the ADR-0043 game-node shape of one admitted Game
// platform module (ADR-0048). Its Wings component alone owns game containers
// through the approved Docker socket and keeps its data at its own host path.
type GameNodeModule struct {
	ModuleRef string
	// WingsComponent receives the Docker socket and the self-path data volume.
	WingsComponent string
	// ReadableConfigFiles makes the governed startup files readable by an
	// unprivileged image user; they carry no secret material, which reaches
	// the containers only as custody files.
	ReadableConfigFiles bool
}

var gameNodeModules = map[string]GameNodeModule{
	pterodactylWorkloadModuleID: {ModuleRef: pterodactylWorkloadModuleID, WingsComponent: "wings"},
	// The Pelican Panel image runs as www-data.
	pelicanWorkloadModuleID:   {ModuleRef: pelicanWorkloadModuleID, WingsComponent: "wings", ReadableConfigFiles: true},
	calagopusWorkloadModuleID: {ModuleRef: calagopusWorkloadModuleID, WingsComponent: "wings"},
}

// GameNodeModuleFor returns the game-node shape of moduleRef; only the
// admitted Game platform modules have one.
func GameNodeModuleFor(moduleRef string) (GameNodeModule, bool) {
	module, ok := gameNodeModules[moduleRef]
	return module, ok
}

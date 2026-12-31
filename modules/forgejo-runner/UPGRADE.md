# Forgejo Runner 13

[Version 13](https://forgejo.org/2026-08-runner-release-v13/) rejects invalid
expressions and matrices. It warns and ignores the legacy commands
`set-output`, `set-env` and `add-path`. Write to `$FORGEJO_OUTPUT`,
`$FORGEJO_ENV` and `$FORGEJO_PATH` respectively. Jobs that relied on automatic
registry sign-in from `DOCKER_USERNAME` and `DOCKER_PASSWORD` need explicit
`container.credentials`.

The StackKits runner keeps its registration in `/data/.runner`, cache volume,
port 8088 and host label. The startup command regenerates the configuration
and reuses the registration. It uses no retired Gitea environment overrides
or network mode setting. Docker access stays disabled inside the sandbox.
No store conversion is required for a registration from 12.13.3.

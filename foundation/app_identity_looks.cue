// The look of an application made from the Stack Identity, one template per
// application and pinned release. Every selector was checked against that
// release; a release that renames one shows its own look there. Placeholders are
// those of internal/resolvedplan/brand_look.go.
package foundation

#AppIdentityLooks: [string]: #AppModuleV3IdentityTemplate
AppIdentityLooks: #AppIdentityLooks & {
	// Jellyfin 12: its theme is a set of custom properties, so its own controls
	// take the colour over. The background gives way to the artwork of a title.
	jellyfin: {format: "css", parts: [
		":root[data-theme=\"dark\"]{--jf-palette-primary-main:{accent};--jf-palette-primary-mainChannel:{accent-rgb};--jf-palette-primary-light:{accent-soft};--jf-palette-primary-dark:{accent-strong};--jf-palette-primary-contrastText:{accent-ink};--jf-palette-secondary-main:{accent};--jf-palette-secondary-mainChannel:{accent-rgb};--jf-palette-secondary-light:{accent-soft};--jf-palette-secondary-dark:{accent-strong};--jf-palette-secondary-contrastText:{accent-ink};--jf-palette-background-default:{ground-dark};--jf-palette-background-paper:{surface-dark};--jf-palette-AppBar-defaultBg:{surface-dark}}",
		":root[data-theme=\"dark\"]{--home-background:url(\"{background-dark}\")}\n:root[data-theme=\"dark\"] .backgroundContainer:not(.withBackdrop){background-image:var(--home-background);background-size:cover;background-position:center}",
		":root{--home-logo:url(\"{logo}\")}\n.pageTitleWithDefaultLogo{background-image:var(--home-logo)!important;background-size:contain;background-position:0 50%;background-repeat:no-repeat}\nheader .MuiButton-startIcon img[src*=\"icon-transparent\"],.adminDrawerLogo img{content:var(--home-logo)}\n#loginPage .padded-left::before{content:\"\";display:block;height:6.5em;margin:0 0 1.2em;background:var(--home-logo) center/contain no-repeat}",
	]}
	// Emby 4.10 computes its tones from the parts of hsl().
	emby: {format: "css", parts: [
		"html.theme-dark.accent-emby{--theme-primary-color-hue:{accent-hue};--theme-primary-color-saturation:{accent-saturation};--theme-primary-color-lightness:{accent-lightness};--theme-accent-text-color:{accent-soft};--theme-accent-text-color-darkbg:{accent-soft};--background-hue:{accent-hue};--background-saturation:16%;--background-lightness:9%}",
		".theme-dark .backgroundContainer:not(.withBackdrop){background-image:url(\"{background-dark}\");background-size:cover;background-position:center}",
		":root{--home-logo:url(\"{logo}\")}\n.pageTitleWithDefaultLogo{background-image:var(--home-logo)!important;background-size:contain;background-position:0 50%;background-repeat:no-repeat}",
	]}
	// Immich 3 has a light and a dark look and both take the colour.
	immich: {format: "css", parts: [
		":root:not(.dark){--immich-primary:{accent-strong-rgb};--immich-ui-primary-50:color-mix(in oklab,{accent-strong} 7%,white);--immich-ui-primary-100:color-mix(in oklab,{accent-strong} 16%,white);--immich-ui-primary-200:color-mix(in oklab,{accent-strong} 34%,white);--immich-ui-primary-300:color-mix(in oklab,{accent-strong} 55%,white);--immich-ui-primary-400:color-mix(in oklab,{accent-strong} 78%,white);--immich-ui-primary-500:{accent-strong};--immich-ui-primary-600:color-mix(in oklab,{accent-strong} 82%,black);--immich-ui-primary-700:color-mix(in oklab,{accent-strong} 66%,black);--immich-ui-primary-800:color-mix(in oklab,{accent-strong} 48%,black);--immich-ui-primary-900:color-mix(in oklab,{accent-strong} 32%,black);--immich-ui-primary-950:color-mix(in oklab,{accent-strong} 20%,black)}\n.dark{--immich-dark-primary:{accent-soft-rgb};--immich-ui-primary-950:color-mix(in oklab,{accent-soft} 10%,white);--immich-ui-primary-900:color-mix(in oklab,{accent-soft} 20%,white);--immich-ui-primary-800:color-mix(in oklab,{accent-soft} 40%,white);--immich-ui-primary-700:color-mix(in oklab,{accent-soft} 60%,white);--immich-ui-primary-600:color-mix(in oklab,{accent-soft} 80%,white);--immich-ui-primary-500:{accent-soft};--immich-ui-primary-400:color-mix(in oklab,{accent-soft} 58%,black);--immich-ui-primary-300:color-mix(in oklab,{accent-soft} 46%,black);--immich-ui-primary-200:color-mix(in oklab,{accent-soft} 35%,black);--immich-ui-primary-100:color-mix(in oklab,{accent-soft} 20%,black);--immich-ui-primary-50:color-mix(in oklab,{accent-soft} 13%,black)}",
		"section.isolate:has(>.-z-10){background:url(\"{background-light}\") center/cover}\nsection.isolate>.-z-10{display:none}",
		".dark section.isolate:has(>.-z-10){background:url(\"{background-dark}\") center/cover}",
		"img[alt=\"Immich logo\"]{content:url(\"{logo}\");object-fit:contain;object-position:0 50%}",
	]}
	// Cloudreve 4 keeps its looks as JSON by colour and shows HTML below the
	// sign-in form.
	cloudreveTheme: {format: "json", parts: ["{\"{accent}\":{\"light\":{\"palette\":{\"primary\":{\"main\":\"{accent-strong}\",\"contrastText\":\"#ffffff\"},\"secondary\":{\"main\":\"{accent}\"}}},\"dark\":{\"palette\":{\"primary\":{\"main\":\"{accent-soft}\"},\"secondary\":{\"main\":\"{accent}\"}}}}}"]}
	cloudreveSignIn: {format: "html", parts: ["<style>body:has(input[type=email],input[type=password]) #root>div{background:url(\"{background-light}\") center/cover}</style>"]}
	accent: {format: "plain", parts: ["{accent}"]}
	logo: {format: "plain", parts: ["{logo}"]}
	logoFile: {format: "plain", parts: ["{logo-svg}"]}
	backgroundDark: {format: "plain", parts: ["{background-dark}"]}
	homeName: {format: "html", parts: ["{home-name}"]}
	// Home Assistant takes a theme file; internal/hastackkits makes it the default
	// one while nobody chose another.
	homeAssistant: {format: "plain", parts: ["# The look of this homelab. StackKits writes it from the Stack Identity.\nHomelab:\n  primary-color: \"{accent-strong}\"\n  accent-color: \"{accent}\"\n  text-primary-color: \"#ffffff\"\n  app-header-background-color: \"{accent-strong}\"\n  app-header-text-color: \"#ffffff\"\n  sidebar-selected-icon-color: \"{accent-strong}\"\n  sidebar-selected-text-color: \"{accent-strong}\"\n  modes:\n    light:\n      primary-background-color: \"{ground-light}\"\n      lovelace-background: \"center / cover no-repeat fixed url('{background-light}')\"\n    dark:\n      primary-color: \"{accent-soft}\"\n      text-primary-color: \"{ground-dark}\"\n      app-header-background-color: \"{surface-dark}\"\n      sidebar-selected-icon-color: \"{accent-soft}\"\n      sidebar-selected-text-color: \"{accent-soft}\"\n      primary-background-color: \"{ground-dark}\"\n      card-background-color: \"{surface-dark}\"\n      sidebar-background-color: \"{ground-dark}\"\n      lovelace-background: \"center / cover no-repeat fixed url('{background-dark}')\"\n"]}
	// Nextcloud runs this before each start (modules/nextcloud installs it).
	nextcloud: {format: "plain", parts: [
		"#!/usr/bin/env php\n<?php\n// StackKits gives Nextcloud the name, colour, logo and background of this\n// homelab before each start. A value is written only while it is Nextcloud's own\n// default or the one written here last; what an administrator chose stays. A\n// failure never keeps Nextcloud from starting.\nfunction occ(string ...$arguments): ?string {\n\texec('php /var/www/html/occ --no-interaction ' . implode(' ', array_map('escapeshellarg', $arguments)) . ' 2>/dev/null', $lines, $code);\n\treturn $code === 0 ? implode(\"\\n\", $lines) : null;\n}\nfunction values(string $app): ?array {\n\t$listed = json_decode(occ('config:list', '--private', '--output=json', $app) ?? '', true);\n\treturn is_array($listed) ? ($listed['apps'][$app] ?? []) : null;\n}\n// What Nextcloud shows now: nothing of its own, or the digest of the file.\nfunction shown(array $theming, string $key): string {\n\t$file = glob(\"/var/www/html/data/appdata_*/theming/global/images/$key\")[0] ?? '';\n\treturn ($theming[$key . 'Mime'] ?? '') === '' || $file === '' ? '' : hash_file('sha256', $file);\n}\nfunction look(string $color, string $ground, string $background, string $logo): void {\n\t[$theming, $ours] = [values('theming'), values('stackkit')];\n\tif ($theming === null || $ours === null) {\n\t\treturn;\n\t}\n\t$name = trim((string)@file_get_contents('/etc/stackkit/identity/home-name'));\n\tforeach (['name' => $name, 'primary_color' => $color] as $key => $wanted) {\n\t\t[$now, $last] = [$theming[$key] ?? '', $ours[\"theming-$key\"] ?? ''];\n\t\tif ($wanted !== '' && $now !== $wanted && $now === $last && occ('theming:config', $key, $wanted) !== null) {\n\t\t\tocc('config:app:set', 'stackkit', \"theming-$key\", \"--value=$wanted\");\n\t\t}\n\t}\n\tforeach (['logo' => $logo, 'logoheader' => $logo, 'background' => $background] as $key => $uri) {\n\t\t[$source, $last] = [hash('sha256', $uri), explode(' ', $ours[\"theming-$key\"] ?? ' ')];\n\t\tif ($uri === '' || $last[0] === $source || shown($theming, $key) !== $last[1]) {\n\t\t\tcontinue;\n\t\t}\n\t\t$file = \"/tmp/stackkit-$key.svg\";\n\t\tfile_put_contents($file, base64_decode(substr($uri, strpos($uri, ',') + 1)));\n\t\tif (occ('theming:config', $key, $file) !== null) {\n\t\t\tif ($key === 'background') {\n\t\t\t\tocc('theming:config', 'background_color', $ground);\n\t\t\t}\n\t\t\tocc('config:app:set', 'stackkit', \"theming-$key\", \"--value=$source \" . shown(values('theming') ?? [], $key));\n\t\t}\n\t\tunlink($file);\n\t}\n}\n$look = ['{accent-strong}', '{ground-light}', '{background-light}'];",
		"$logo = '{logo}';",
		"try {\n\tlook(...$look, logo: $logo ?? '');\n} catch (Throwable) {\n\techo \"The look of this homelab was not set.\\n\"; // {accent}\n}\n",
	]}
	nameFile: {format: "plain", parts: ["{home-name}"]}
}

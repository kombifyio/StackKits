package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/installer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/netenv"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/publicpath"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const architectureV2DomainOverride = "network.domain.base"

func runArchitectureV2Init(cmd *cobra.Command, args []string, wd string) error {
	dataProfile, err := runtimeprofile.FromBootEnv()
	if err != nil {
		return err
	}
	if err := resolveArchitectureV2InitOwnerSource(); err != nil {
		return err
	}
	if err := validateArchitectureV2InitFlags(cmd); err != nil {
		return err
	}
	stackkitName, prompt, err := selectArchitectureV2InitKit(args)
	if err != nil {
		return err
	}
	offlineBundle, err := admittedOfflineBundleForInit(commandContext(cmd), dataProfile, wd)
	if err != nil {
		return err
	}

	service, err := architecturev2.NewEmbeddedService(architecturev2.StackKitsV2Contract(version))
	if err != nil {
		return fmt.Errorf("load embedded Architecture v2 authoring authority: %w", err)
	}
	profile := stackspecmigration.KitProfile(stackkitName)
	authoring, err := service.InitialStackSpecAuthoringContract(profile)
	if err != nil {
		return fmt.Errorf("load %s authoring contract: %w", stackkitName, err)
	}
	if strings.TrimSpace(initOwnerSource) == "local" && authoring.StandaloneOwner == nil {
		return fmt.Errorf("%s does not publish a CUE-owned standalone local owner contract", stackkitName)
	}
	if strings.TrimSpace(initOwnerSource) == "local" {
		// A verify-only Fleet member never becomes a second enrollment authority.
		var memberDenial *localevidence.MemberSigningDenial
		if _, err := localevidence.LoadOwnerCustody(wd); errors.As(err, &memberDenial) {
			return err
		}
	}

	var validation architecturev2.StackSpecValidation
	var resolvedAxes *stackspecintent.OnboardingAxes
	if strings.TrimSpace(initCandidateSpec) != "" {
		validation, err = readArchitectureV2InitCandidate(cmd, service, profile, wd)
		if err != nil {
			return err
		}
	} else {
		bootstrap, err := stackspecintent.InitialBootstrapLevel(initBootstrapLevel)
		if err != nil {
			return err
		}
		zoneKind, err := stackspecintent.ParseAddressZoneKind(initAddressZone)
		if err != nil {
			return err
		}
		localOnly, err := resolveInitLocalOnlyFlag()
		if err != nil {
			return err
		}
		lang := installer.ResolveLanguage("")
		requestedDomain := strings.TrimSpace(initDomain)
		if localOnly {
			if zoneKind != "" && zoneKind != stackspecintent.AddressZoneLocalOnly {
				return errors.New(installer.Msg(lang, "init_conflict_local_only_zone", zoneKind))
			}
			if requestedDomain != "" && !resolvedplan.IsLocalOnlyZone(requestedDomain) {
				return errors.New(installer.Msg(lang, "init_conflict_local_only_domain", requestedDomain))
			}
			zoneKind = stackspecintent.AddressZoneLocalOnly
			if requestedDomain == "" {
				requestedDomain = stackspecintent.LocalOnlyCanonicalZone
			}
		}
		if dataProfile.FullLocal() && zoneKind == "" && requestedDomain == "" {
			zoneKind = stackspecintent.AddressZoneLocalOnly
			requestedDomain = stackspecintent.LocalOnlyCanonicalZone
		}
		if zoneKind == stackspecintent.AddressZoneLocalOnly && requestedDomain == "" {
			requestedDomain = stackspecintent.LocalOnlyCanonicalZone
		}
		if zoneKind == stackspecintent.AddressZoneLocalOnly && stackkitName == "cloud-kit" {
			return errors.New(installer.Msg(lang, "init_cloud_kit_no_local_only",
				stackspecintent.AddressZoneCustomDomain, stackspecintent.AddressZoneKombifyMe, stackspecintent.AddressZoneLocalOnly))
		}
		if zoneKind == stackspecintent.AddressZoneCustomDomain && requestedDomain == "" {
			if initNonInteractive {
				return fmt.Errorf("--address-zone=%s requires an explicit --domain (e.g. example.com)", stackspecintent.AddressZoneCustomDomain)
			}
			if prompt == nil {
				prompt = newPrompter()
			}
			requestedDomain, err = prompt.inputString("Custom domain (e.g. example.com)", "")
			if err != nil {
				return fmt.Errorf("custom domain override: %w", err)
			}
			requestedDomain = strings.TrimSpace(requestedDomain)
			if requestedDomain == "" {
				return fmt.Errorf("--address-zone=%s requires a non-empty --domain", stackspecintent.AddressZoneCustomDomain)
			}
		}
		// Standard remote-access default for Basement Kit: when no own domain
		// and no explicit local-only choice was made, register/resume at
		// kombify Me and allocate <base>.kombify.me before Init.
		if stackkitName == "basement-kit" && requestedDomain == "" && (zoneKind == "" || zoneKind == stackspecintent.AddressZoneKombifyMe) {
			enrollEmail, _, _ := localevidence.ResumeOwnerIdentity(wd, initOwnerEmail, initOwnerUsername, initOwnerDisplayName)
			if strings.TrimSpace(enrollEmail) == "" {
				enrollEmail = strings.TrimSpace(os.Getenv("STACKKIT_ADMIN_EMAIL"))
			}
			enrollName, _ := architectureV2InitName(wd)
			timeout := 10 * time.Minute
			if raw := strings.TrimSpace(os.Getenv("STACKKIT_ME_VERIFY_TIMEOUT")); raw != "" {
				if parsed, parseErr := time.ParseDuration(raw); parseErr == nil && parsed > 0 {
					timeout = parsed
				}
			}
			pollInterval := 3 * time.Second
			if raw := strings.TrimSpace(os.Getenv("STACKKIT_ME_VERIFY_POLL_INTERVAL")); raw != "" {
				if parsed, parseErr := time.ParseDuration(raw); parseErr == nil && parsed > 0 {
					pollInterval = parsed
				}
			}
			lang := installer.ResolveLanguage("")
			enrolled, enrollErr := mereach.Enroll(commandContext(cmd), wd, mereach.EnrollOptions{
				Email:          enrollEmail,
				HomelabName:    enrollName,
				API:            mereach.DefaultAPI,
				AcceptLanguage: lang,
				NonInteractive: initNonInteractive,
				Wait:           !initNonInteractive,
				PollInterval:   pollInterval,
				Timeout:        timeout,
				OnPending: func(targetEmail string) {
					fmt.Fprintln(cmd.ErrOrStderr(), installer.Msg(lang, "me_verify_click", targetEmail))
				},
			})
			if enrollErr != nil {
				return enrollErr
			}
			requestedDomain = enrolled.Domain
			zoneKind = stackspecintent.AddressZoneKombifyMe
		}
		var domain string
		var usedFallback bool
		if zoneKind == stackspecintent.AddressZoneCustomDomain {
			// No-silent-downgrade guard: an explicit custom-domain zone never
			// falls back to kombify.me.
			domain = strings.ToLower(strings.Trim(requestedDomain, "."))
		} else {
			domain, usedFallback, err = defaultArchitectureV2InitDomain(stackkitName, requestedDomain)
			if err != nil {
				return err
			}
		}
		if stackkitName == "cloud-kit" && requestedDomain == "" {
			printInfo("No custom domain given; using kombify.me for public access")
		} else if usedFallback {
			printWarning("%s is not pointed at this host yet; using kombify.me", requestedDomain)
		}
		detected := netenv.Detect(context.Background())
		if err := admitArchitectureV2InitPlacement(stackkitName, domain, detected); err != nil {
			return err
		}
		if containsString(authoring.RequiredOverrides, architectureV2DomainOverride) && domain == "" {
			if initNonInteractive {
				return fmt.Errorf("%s requires --domain as the CUE-owned %s authoring override", stackkitName, architectureV2DomainOverride)
			}
			if prompt == nil {
				prompt = newPrompter()
			}
			domain, err = prompt.inputString("Domain (required by this StackKit)", "")
			if err != nil {
				return fmt.Errorf("domain authoring override: %w", err)
			}
			domain = strings.TrimSpace(domain)
			if domain == "" {
				return fmt.Errorf("%s requires a non-empty --domain authoring override", stackkitName)
			}
		}
		signInOrigin := strings.TrimSpace(initSignInOrigin)
		if signInOrigin == "" {
			signInOrigin = strings.TrimSpace(os.Getenv("STACKKIT_SIGN_IN_ORIGIN"))
		}
		// The identity origin is decided here, after any prompt and before
		// any passkey can bind to it.
		if err := admitArchitectureV2IdentityOrigin(domain, signInOrigin); err != nil {
			return err
		}
		// Validate the 3-axis onboarding contract (Workloads/Kit, Address Zone,
		// Setup Style). Unbound bare kombify.me remains admissible for cloud-kit
		// before `stackkit address bind`, unless an incompatible zone was requested.
		unboundKombifyMe := stackkitName == "cloud-kit" && strings.EqualFold(strings.Trim(strings.TrimSpace(domain), "."), stackspecintent.KombifyMeParentDomain) &&
			(zoneKind == "" || zoneKind == stackspecintent.AddressZoneKombifyMe)
		if !unboundKombifyMe {
			axes, axesErr := stackspecintent.ResolveOnboardingAxes(stackspecintent.OnboardingAxesInput{
				Kit:            stackkitName,
				UseCases:       initUseCases,
				ZoneKind:       zoneKind,
				Domain:         domain,
				SignInOrigin:   signInOrigin,
				BootstrapLevel: initBootstrapLevel,
			})
			if axesErr != nil {
				return axesErr
			}
			resolvedAxes = &axes
			if domain == "" && zoneKind == stackspecintent.AddressZoneLocalOnly {
				domain = axes.AddressZone.Zone
			}
		}
		if !initNonInteractive && !commandFlagChanged(cmd, "use-case") {
			selected, picked, pickErr := pickKitOptionalUseCasesIfTerminal(os.Stderr)
			if pickErr != nil {
				return pickErr
			}
			if picked {
				initUseCases = selected
			}
		}

		if !initNonInteractive && !commandFlagChanged(cmd, "notify-ntfy-topic") {
			topic, askErr := askOwnerNtfyTopicIfTerminal(os.Stderr)
			if askErr != nil {
				return askErr
			}
			initNotifyNtfyTopic = topic
		}

		name, normalizedName := architectureV2InitName(wd)
		if normalizedName {
			printInfo("Using normalized deployment contract ID %q for workspace %q", name, filepath.Base(filepath.Clean(wd)))
		}
		platform := strings.TrimSpace(initPlatform)
		moduleProfiles, err := parseInitModuleProfiles()
		if err != nil {
			return err
		}
		useCaseAlternatives, err := parseInitSelections("use-case-alternative", initUseCaseAlternatives)
		if err != nil {
			return err
		}
		services, err := parseInitSelections("platform-service", initPlatformServices)
		if err != nil {
			return err
		}
		useCaseCapabilities, err := parseInitCapabilitySelections(initUseCaseCapabilities)
		if err != nil {
			return err
		}
		dataCapacity, err := parseInitDataCapacity(initDataCapacity)
		if err != nil {
			return err
		}
		workloadSites, err := parseInitSelections("workload-site", initWorkloadSites)
		if err != nil {
			return err
		}
		cloudDataConsent, err := parseInitCloudDataConsent(initCloudDataConsent)
		if err != nil {
			return err
		}
		validation, err = service.MaterializeInitialStackSpec(profile, architecturev2.AuthoringOverrides{
			DataProfile:          dataProfile,
			OfflineBundle:        offlineBundle,
			CatalogDefaults:      initCatalogDefaults,
			APIVersion:           architectureV2InitAPIVersion(),
			Name:                 name,
			DomainBase:           domain,
			SignInOrigin:         signInOrigin,
			Platform:             platform,
			EnableCapabilities:   initCapabilities(wd, stackkitName, domain),
			UseCases:             initUseCases,
			ComputeTier:          initComputeTier,
			ModuleProfiles:       moduleProfiles,
			UseCaseAlternatives:  useCaseAlternatives,
			PlatformServices:     services,
			UseCaseCapabilities:  useCaseCapabilities,
			DataCapacityDemands:  dataCapacity,
			HardwareProfile:      initHardwareProfile,
			NtfyTopic:            initNotifyNtfyTopic,
			NtfyServerURL:        initNotifyNtfyServer,
			BootstrapLevel:       string(bootstrap.Level),
			BootstrapLevelSource: string(bootstrap.Source),
			Timezone:             initTimezone,
			Locale:               initLocale,
			WorkloadSites:        workloadSites,
			CloudDataConsent:     cloudDataConsent,
		})
		if failure, explained := explainChoice(cmd, args, err); explained {
			return failure
		}
		if err != nil {
			return fmt.Errorf("materialize %s initial StackSpec from CUE authority: %w", stackkitName, err)
		}
	}
	// Candidate specs and newly authored intent share the same admission. A
	// candidate never silently acquires or loses Full Local from the environment.
	document, err := stackspecmigration.Read(validation.CanonicalStackSpec)
	if err != nil {
		return err
	}
	if document.V2 == nil {
		return fmt.Errorf("initial StackSpec has no native identity")
	}
	if err := runtimeprofile.AdmitSpec(document.V2.DataProfile); err != nil {
		return err
	}
	if (document.V2.OfflineBundle == nil) != (offlineBundle == nil) ||
		(document.V2.OfflineBundle != nil && offlineBundle != nil && *document.V2.OfflineBundle != *offlineBundle) {
		return fmt.Errorf("initial StackSpec offlineBundle does not match the verified preinstalled bundle; author a matching candidate instead of replacing its intent")
	}
	var ownerBinding localevidence.LocalBinding
	var ownerEmail, ownerUsername, ownerDisplayName string
	if strings.TrimSpace(initOwnerSource) == "local" {
		// Check the owner identity before anything is written: a persisted
		// StackSpec would turn the retry with --owner-email into a CAS refusal.
		ownerEmail, ownerUsername, ownerDisplayName = localevidence.ResumeOwnerIdentity(wd, initOwnerEmail, initOwnerUsername, initOwnerDisplayName)
		if err := architectureV2RequireRealOwnerEmail(ownerEmail); err != nil {
			return err
		}
		if stackkitName == "cloud-kit" {
			address, err := architectureV2CanonicalAddress(validation.CanonicalStackSpec)
			if err != nil {
				return err
			}
			// Established identity custody remains loadable and resumable. A
			// changed origin is separately refused by custody reconciliation.
			if _, loadErr := localevidence.LoadCloudRuntimeCustody(wd); errors.Is(loadErr, localevidence.ErrCloudRuntimeCustodyMissing) {
				if err := address.ValidateSessionCookieScope(); err != nil {
					return err
				}
			} else if loadErr != nil {
				return loadErr
			}
		}
		ownerBinding, err = architectureV2CanonicalOwnerBinding(
			validation.CanonicalStackSpec,
			authoring.StandaloneOwner,
		)
		if err != nil {
			return fmt.Errorf("select local owner binding from canonical StackSpec: %w", err)
		}
	}
	loader := config.NewLoader(wd)
	specPath, displayPath, _, err := loader.ResolveStackSpecPathForRead(specFile)
	if err != nil {
		return err
	}
	var replaced []byte
	if strings.TrimSpace(initCandidateSpec) != "" {
		replaced, err = os.ReadFile(specPath) // #nosec G304 -- resolved workspace StackSpec path
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("read the setup this candidate replaces: %w", err)
		}
		if validation, err = initCandidateKeepingHome(service, wd, replaced, validation); err != nil {
			return err
		}
	}
	request := stackspecintent.Request{
		WorkspaceRoot:    wd,
		SpecPath:         specPath,
		Candidate:        validation.CanonicalStackSpec,
		ExpectedSpecHash: initExpectedSpecHash,
		BuildVersion:     version,
		Authority:        service,
		// Only an explicit candidate states the owner's settlement; intent this
		// command materializes from the kit template never does.
		AdmitPrivilegedRouteSettlement: strings.TrimSpace(initCandidateSpec) != "",
	}
	if err := admitPreinstalledInit(cmd, wd, stackkitName, validation.CanonicalStackSpec, service, &request); err != nil {
		return err
	}
	result, err := stackspecintent.Persist(request)
	if err != nil {
		var storeErr *stackspecintent.Error
		if errors.As(err, &storeErr) && storeErr.CurrentSpecHash != "" &&
			(storeErr.Code == stackspecintent.ErrCASRequired || storeErr.Code == stackspecintent.ErrCASConflict) {
			return fmt.Errorf("persist canonical Architecture v2 StackSpec: %w; current spec hash: %s. Review the current intent, then retry with --expected-spec-hash %s",
				err, storeErr.CurrentSpecHash, storeErr.CurrentSpecHash)
		}
		if errors.As(err, &storeErr) && storeErr.Code == stackspecintent.ErrSettlementOnly {
			return fmt.Errorf("persist canonical Architecture v2 StackSpec: %w; stored intent revision: %s. Settle each named policy as local-only, or keep it remote with ownerRemoteOptIn, human+device authentication and owner step-up. Remove lanStepDown and let `stackkit migrate --bootstrap-level` replace the other settings this release has retired. Change nothing else",
				err, storeErr.CurrentSpecHash)
		}
		return fmt.Errorf("persist canonical Architecture v2 StackSpec: %w", err)
	}
	noteHomeOpened(wd, replaced, validation.CanonicalStackSpec)
	if result.Settlement != nil {
		refs := make([]string, 0, len(result.Settlement.Policies))
		for ref := range result.Settlement.Policies {
			refs = append(refs, ref)
		}
		sort.Strings(refs)
		for _, ref := range refs {
			printSuccess("Settled privileged access policy %s: %s", ref, result.Settlement.Policies[ref])
		}
	}
	if canonicalAddr, addrErr := architectureV2CanonicalAddress(validation.CanonicalStackSpec); addrErr == nil &&
		resolvedplan.IsLocalOnlyZone(canonicalAddr.Domain) {
		// A local-only workspace must never retain an earlier Me registration
		// in local custody (so background pollers such as ownappfirewall never
		// call kombify Me). Delete locally only — zero outbound calls.
		_ = mereach.RemoveRegistration(wd)
	}

	switch result.Outcome {
	case stackspecintent.OutcomeCreated:
		printSuccess("Created canonical Architecture v2 spec: %s", displayPath)
	case stackspecintent.OutcomeReplaced:
		printSuccess("Replaced canonical Architecture v2 spec by expected hash: %s", displayPath)
	case stackspecintent.OutcomeAlreadyApplied:
		printSuccess("Canonical Architecture v2 spec is already current: %s", displayPath)
	}
	if strings.TrimSpace(initOwnerSource) == "local" {
		custody, err := localevidence.EstablishOwnerCustody(wd, localevidence.OwnerCustodyRequest{
			Binding: ownerBinding,
			Trust: localevidence.TrustProfile{
				IdentityProvider:     authoring.StandaloneOwner.IdentityProvider,
				CertificateAuthority: authoring.StandaloneOwner.CertificateAuthority,
				HumanAuthorityRef:    authoring.StandaloneOwner.HumanAuthorityRef,
				HumanIssuerRef:       authoring.StandaloneOwner.HumanIssuerRef,
				TrustDomainRef:       authoring.StandaloneOwner.TrustDomainRef,
			},
			Email: ownerEmail, Username: ownerUsername, DisplayName: ownerDisplayName,
		})
		if err != nil {
			return fmt.Errorf("establish local owner custody: %w", err)
		}
		printSuccess("Established local owner custody: %s", custody.OwnerRef)
		if stackkitName == "basement-kit" && result.Outcome == stackspecintent.OutcomeCreated {
			canonicalAddr, addrErr := architectureV2CanonicalAddress(validation.CanonicalStackSpec)
			if addrErr != nil || !resolvedplan.IsLocalOnlyChildZone(canonicalAddr.Domain) {
				pinned, site, err := pinArchitectureV2SignInOwnerKey(wd, specPath, service, validation.CanonicalStackSpec, result.SpecHash)
				if err != nil {
					return err
				}
				if site != "" {
					validation.CanonicalStackSpec = pinned
					printSuccess("Sign-in site: https://%s (fixed for life; served at home without kombify)", site)
				}
			}
		}
		// A Modern Homelab's Home node runs the Basement core, so it needs the same
		// runtime custody; its Cloud node is a member and never runs init.
		if stackkitName == productkits.Basement || stackkitName == productkits.Cloud || stackkitName == productkits.Modern {
			runtimeAddress, err := architectureV2CanonicalAddress(validation.CanonicalStackSpec)
			if err != nil {
				return fmt.Errorf("read %s runtime domain: %w", stackkitName, err)
			}
			if stackkitName == "cloud-kit" {
				// The Cloud core routes flatten a bound prefix into every
				// service host; PocketID and TinyAuth must serve the same hosts.
				runtimeCustody, err := localevidence.EstablishCloudRuntimeCustody(wd, runtimeAddress)
				if err != nil {
					return fmt.Errorf("establish Cloud runtime custody: %w", err)
				}
				printSuccess("Established owner-bound Cloud runtime custody: %s", runtimeCustody.KeyID)
			} else {
				// 0 selects the kit human-issuer default from the CUE authority
				// (basement-kit/stackfile.cue sessionTTLSeconds, currently 900).
				var network struct {
					Network struct {
						DNS struct {
							Servers []string `json:"servers"`
						} `json:"dns"`
					} `json:"network"`
				}
				if err := json.Unmarshal(validation.CanonicalStackSpec, &network); err != nil {
					return err
				}
				upstream := network.Network.DNS.Servers
				if !dataProfile.FullLocal() && len(upstream) == 0 {
					// A standard or home-only home without explicit upstream DNS
					// still needs working external DNS forwarding so phones using
					// the home's LAN resolver keep internet access.
					upstream = localevidence.DefaultLANDNSUpstream()
				}
				dnsOptions := localevidence.LANDNSOptions{FullLocal: dataProfile.FullLocal(), Upstream: upstream}
				runtimeCustody, err := localevidence.EstablishBasementRuntimeCustodyForSpec(wd, specPath, runtimeAddress.Domain, 0, dnsOptions)
				if err != nil {
					return fmt.Errorf("establish Basement runtime custody: %w", err)
				}
				printSuccess("Established owner-bound Basement runtime custody: %s", runtimeCustody.KeyID)
			}
		}
		secretCount, err := materializeArchitectureV2LocalSecrets(wd, validation.CanonicalStackSpec)
		if err != nil {
			return fmt.Errorf("establish workload secret custody: %w", err)
		}
		if secretCount > 0 {
			printSuccess("Established %d owner-bound workload secret custodies", secretCount)
		}
		printInfo("Local execution binding: %s / %s / %s", custody.Binding.SiteRef, custody.Binding.NodeRef, custody.Binding.ChannelRef)
	}
	printInfo("StackKit: %s", stackkitName)
	if resolvedAxes != nil {
		printInfo("Address zone: %s (%s; TLS: %s, cookies: %s)", resolvedAxes.AddressZone.Kind, resolvedAxes.AddressZone.Zone, resolvedAxes.AddressZone.TLSMode, resolvedAxes.AddressZone.CookieMode)
	}
	if persisted, levelErr := stackspecintent.BootstrapLevelFromCanonicalStackSpec(validation.CanonicalStackSpec); levelErr != nil {
		return levelErr
	} else {
		printInfo("Bootstrap level: %s (%s; Tier-1 core safety mandatory; Tier-2a setup actions: %t; Tier-2b personalization: %t)", persisted.Level, persisted.Source, persisted.Level.RunsTier2a(), persisted.Level.RunsTier2b())
	}
	if strings.TrimSpace(initOwnerSource) != "local" {
		printWarning("No local owner was established, so apply will refuse this workspace. Establish the owner with: %s", publicpath.CustodyRepairCommand(displayPath))
	}
	if document, readErr := stackspecmigration.Read(validation.CanonicalStackSpec); readErr == nil && document.Version == stackspecmigration.SourceVersionV2Alpha1 {
		printWarning("Explicit v2alpha1 compatibility adapter: install.computeTier selects the legacy kit graph. Native v2alpha2 uses module-local profiles.")
	}
	printInfo("Spec hash: %s", result.SpecHash)
	if authoring.Status == "preview" {
		printWarning("%s native Architecture v2 authoring is preview.", stackkitName)
	}
	printArchitectureV2InitSummary(displayPath)
	return nil
}

func architectureV2CanonicalOwnerBinding(canonicalStackSpec []byte, authoring *architecturev2.StandaloneOwnerAuthoring) (localevidence.LocalBinding, error) {
	if authoring == nil {
		return localevidence.LocalBinding{}, errors.New("CUE-owned standalone local owner contract is missing")
	}
	view, err := decodeInventorySpecView(canonicalStackSpec)
	if err != nil {
		return localevidence.LocalBinding{}, err
	}
	channelRef := strings.TrimSpace(authoring.ExecutionChannelRef)
	if channelRef == "" {
		return localevidence.LocalBinding{}, errors.New("CUE-owned execution channel is missing")
	}
	if authoredNodeRef := strings.TrimSpace(authoring.NodeRef); authoredNodeRef != "" {
		if node, _, lookupErr := specNodeByID(view, authoredNodeRef); lookupErr == nil {
			return localevidence.LocalBinding{SiteRef: node.SiteRef, NodeRef: node.ID, ChannelRef: channelRef}, nil
		}
	}
	selected := enabledSpecNodes(view)
	if len(selected) != 1 {
		return localevidence.LocalBinding{}, fmt.Errorf(
			"CUE-owned owner node %s/%s is absent and canonical StackSpec contains %d enabled nodes; retain that owner node or provide a single-node standalone candidate",
			strings.TrimSpace(authoring.SiteRef), strings.TrimSpace(authoring.NodeRef), len(selected),
		)
	}
	return localevidence.LocalBinding{SiteRef: selected[0].SiteRef, NodeRef: selected[0].ID, ChannelRef: channelRef}, nil
}

func architectureV2RequireRealOwnerEmail(email string) error {
	if strings.TrimSpace(initOwnerSource) != "local" {
		return nil
	}
	email = strings.TrimSpace(email)
	if email == "" || localevidence.IsPlaceholderOwnerEmail(email) {
		return fmt.Errorf("local owner email is required before init; pass --owner-email")
	}
	return nil
}

func architectureV2CanonicalAddress(canonicalStackSpec []byte) (localevidence.IdentityRuntimeAddress, error) {
	var spec struct {
		Network struct {
			Domain struct {
				Base            string `json:"base"`
				SubdomainPrefix string `json:"subdomainPrefix"`
			} `json:"domain"`
		} `json:"network"`
	}
	if err := json.Unmarshal(canonicalStackSpec, &spec); err != nil {
		return localevidence.IdentityRuntimeAddress{}, err
	}
	domain := strings.TrimSpace(spec.Network.Domain.Base)
	if domain == "" {
		return localevidence.IdentityRuntimeAddress{}, errors.New("canonical StackSpec is missing network.domain.base")
	}
	return localevidence.IdentityRuntimeAddress{Domain: domain, SubdomainPrefix: strings.TrimSpace(spec.Network.Domain.SubdomainPrefix)}, nil
}

// resolveArchitectureV2InitOwnerSource makes the standalone local owner the
// default of native init, because it is the only owner source native init
// accepts: an owner flag implies it, and a person at a terminal is asked for the
// owner address instead of being refused. Scripts (--non-interactive) and
// candidate specs keep stating the owner explicitly.
func resolveArchitectureV2InitOwnerSource() error {
	if strings.TrimSpace(initOwnerSource) != "" {
		return nil
	}
	if strings.TrimSpace(initOwnerEmail) != "" || strings.TrimSpace(initOwnerUsername) != "" || strings.TrimSpace(initOwnerDisplayName) != "" {
		initOwnerSource = "local"
		return nil
	}
	if initNonInteractive || strings.TrimSpace(initCandidateSpec) != "" {
		return nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	initOwnerSource = "local"
	email, err := newPrompter().inputString("Owner email (stays on this machine; becomes the owner login of your homelab)", "")
	if err != nil {
		return fmt.Errorf("prompt owner email: %w", err)
	}
	initOwnerEmail = strings.TrimSpace(email)
	return nil
}

func validateArchitectureV2InitFlags(cmd *cobra.Command) error {
	if err := validateInitCandidateFlags(cmd); err != nil {
		return err
	}
	if _, err := stackspecintent.InitialBootstrapLevel(initBootstrapLevel); err != nil {
		return err
	}
	if _, err := stackspecintent.ParseAddressZoneKind(initAddressZone); err != nil {
		return err
	}
	apiVersion := architectureV2InitAPIVersion()
	if apiVersion != stackspecmigration.APIVersionV2Alpha1 && apiVersion != stackspecmigration.APIVersionV2Alpha2 {
		return fmt.Errorf("unsupported --api-version %q", apiVersion)
	}
	if apiVersion == stackspecmigration.APIVersionV2Alpha2 && strings.TrimSpace(initComputeTier) != "" {
		return fmt.Errorf("--compute-tier is forbidden by native v2alpha2; use --module-compute-profile for each selected module")
	}
	if apiVersion == stackspecmigration.APIVersionV2Alpha1 && len(initModuleComputeProfiles)+len(initModuleStorageProfiles)+len(initModuleAcceleratorProfiles)+len(initUseCaseAlternatives)+len(initUseCaseCapabilities)+len(initPlatformServices) > 0 {
		return fmt.Errorf("module profiles, explicit alternatives and capability modules require --api-version stackkit/v2alpha2")
	}
	if apiVersion == stackspecmigration.APIVersionV2Alpha1 && len(initWorkloadSites)+len(initCloudDataConsent) > 0 {
		return fmt.Errorf("--workload-site and --cloud-data require --api-version stackkit/v2alpha2")
	}
	if source := strings.TrimSpace(initOwnerSource); source != "" && source != "local" {
		return fmt.Errorf("native Architecture v2 standalone init accepts only --owner-source=local")
	}
	return nil
}

func commandFlagChanged(cmd *cobra.Command, name string) bool {
	if cmd == nil {
		return false
	}
	flag := cmd.Flags().Lookup(name)
	return flag != nil && flag.Changed
}

func selectArchitectureV2InitKit(args []string) (string, *prompter, error) {
	stackkitName := ""
	if len(args) > 0 {
		stackkitName = strings.TrimSpace(args[0])
	}
	if strings.ContainsAny(stackkitName, `/\`) {
		return "", nil, fmt.Errorf("native Architecture v2 init accepts a canonical product slug, not a local StackKit path")
	}

	if stackkitName == "" {
		stackkitName = candidateSpecKit()
	}
	if stackkitName == "" {
		stackkitName = string(stackspecmigration.KitProfileBasement)
	}
	if err := productkits.Validate(stackkitName); err != nil {
		return "", nil, err
	}
	return stackkitName, nil, nil
}

func architectureV2InitName(wd string) (string, bool) {
	if explicit := strings.TrimSpace(initName); explicit != "" {
		return explicit, false
	}
	original := filepath.Base(filepath.Clean(wd))
	lower := strings.ToLower(original)
	var normalized strings.Builder
	separatorPending := false
	for _, character := range lower {
		valid := (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9')
		if !valid {
			separatorPending = normalized.Len() > 0
			continue
		}
		if separatorPending {
			normalized.WriteByte('-')
			separatorPending = false
		}
		normalized.WriteRune(character)
	}
	name := strings.Trim(normalized.String(), "-")
	if name == "" {
		name = "stack"
	}
	if name[0] < 'a' || name[0] > 'z' {
		name = "stack-" + name
	}
	return name, name != original
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func printArchitectureV2InitSummary(specPath string) {
	fmt.Println()
	printSuccess("Configuration saved: %s", specPath)
	printInfo("No services have been installed. Review this file before continuing.")
	printInfo("Next: validate your choices with stackkit validate --spec %s", shellArgument(specPath))
	printInfo("Then prepare the deployment with stackkit generate --spec %s", shellArgument(specPath))
	if profile, err := runtimeprofile.FromBootEnv(); err == nil && profile.FullLocal() {
		printInfo("If not done yet, run once while this server is online: env -u KOMBIFY_DATA_PROFILE stackkit host security repair --site-kind home --apply")
		printInfo("It sets up the firewall and the ssh login guard. Full Local downloads nothing, so it cannot install them, and Apply stops without them.")
	}
	printInfo("Keep this directory: it holds your configuration and local lifecycle evidence.")
}

// admitArchitectureV2IdentityOrigin decides the identity origin before the
// Owner passkey exists (homelab identity target §5, §14.2): a kombify.me name
// or an own domain serves a publicly trusted certificate, and lab.home is the
// local-only origin. Any reserved name is refused, and any explicit sign-in
// origin whose host differs from DefaultSignInOriginHost(domain) is refused
// fail-closed because this release serves only the derived sign-in origin.
func admitArchitectureV2IdentityOrigin(domain, explicitSignInOrigin string) error {
	lang := installer.ResolveLanguage("")
	domain = strings.ToLower(strings.Trim(strings.TrimSpace(domain), "."))
	explicitSignInOrigin = strings.ToLower(strings.Trim(strings.TrimSpace(explicitSignInOrigin), "."))
	if domain != "" {
		if _, source := resolvedplan.ResolveIdentityOrigin(domain, ""); source == "reserved-name" {
			return errors.New(installer.Msg(lang, "init_reserved_domain", domain, resolvedplan.ManagedAddressParentDomain))
		}
	}
	if explicitSignInOrigin != "" {
		if !strings.Contains(explicitSignInOrigin, ".") || strings.ContainsAny(explicitSignInOrigin, " \t\r\n/:@") {
			return errors.New(installer.Msg(lang, "init_sign_in_origin_invalid", explicitSignInOrigin))
		}
		if _, source := resolvedplan.ResolveIdentityOrigin(domain, explicitSignInOrigin); source == "reserved-name" {
			return errors.New(installer.Msg(lang, "init_sign_in_origin_reserved", explicitSignInOrigin))
		}
		if domain != "" {
			derived := strings.ToLower(resolvedplan.DefaultSignInOriginHost(domain))
			if explicitSignInOrigin != derived {
				return errors.New(installer.Msg(lang, "init_sign_in_origin_unsupported", explicitSignInOrigin, domain, derived))
			}
		}
		if err := resolvedplan.ValidateExplicitSignInOrigin(domain, explicitSignInOrigin); err != nil {
			return err
		}
	}
	return nil
}

// initCapabilities are the capabilities a new home enables: the ones asked for
// and, with a way in from outside (homeReachedFromOutside), its remote reach. With that
// the applications a person uses are also served to enrolled devices away from
// home. Any other home has no reach path yet when it is set up for the first
// time, so its applications start on the LAN.
func initCapabilities(wd, stackkitName, domain string) []string {
	capabilities := slices.Clone(initEnableCapabilities)
	if stackkitName == productkits.Cloud || !homeReachedFromOutside(wd, domain) || slices.Contains(capabilities, architecturev2.PrivateRemoteAccessCapability) {
		return capabilities
	}
	return append(capabilities, architecturev2.PrivateRemoteAccessCapability)
}

func resolveInitLocalOnlyFlag() (bool, error) {
	if initLocalOnly {
		return true, nil
	}
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("STACKKIT_LOCAL_ONLY")))
	switch raw {
	case "", "0", "false", "no":
		return false, nil
	case "1", "true", "yes":
		return true, nil
	default:
		return false, fmt.Errorf("invalid STACKKIT_LOCAL_ONLY value %q: expected 1/true or 0/false", os.Getenv("STACKKIT_LOCAL_ONLY"))
	}
}

// candidateSpecKit names the Kit of the --candidate-spec file, so adopting an
// existing StackSpec (the owner repair command) needs no Kit argument. A
// candidate on stdin or one that cannot be read leaves the choice to the
// caller; the candidate admission then reports the real problem.
func candidateSpecKit() string {
	path := strings.TrimSpace(initCandidateSpec)
	if path == "" || path == "-" {
		return ""
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- The operator explicitly selects the local candidate StackSpec, which is bounded and compiled below.
	if err != nil || len(raw) == 0 || len(raw) > maxInitCandidateBytes {
		return ""
	}
	document, err := stackspecmigration.Read(raw)
	if err != nil || document.V2 == nil {
		return ""
	}
	return string(document.V2.KitProfile)
}

// pinArchitectureV2SignInOwnerKey writes identity.signInOwnerKey into a newly
// created Basement StackSpec (platform-ko3uj5 slice 4): the Authority's Owner
// Ed25519 public key, from which the immutable key-bound sign-in site
// h<hash>.kombifyid.com derives offline. It never contacts kombify, and a
// spec that already names a sign-in key or an explicit own-domain override is
// kept unchanged. It returns the persisted spec and the derived sign-in host.
func pinArchitectureV2SignInOwnerKey(wd, specPath string, authority *architecturev2.Service, canonical []byte, specHash string) ([]byte, string, error) {
	var document map[string]any
	if err := json.Unmarshal(canonical, &document); err != nil {
		return nil, "", fmt.Errorf("read the created StackSpec for the sign-in key: %w", err)
	}
	identity, _ := document["identity"].(map[string]any)
	if identity == nil {
		identity = map[string]any{}
	}
	if _, present := identity["signInOwnerKey"]; present {
		return nil, "", nil
	}
	if _, present := identity["signInDomainOverride"]; present {
		return nil, "", nil
	}
	key, err := localevidence.LoadOwnerKey(wd)
	if err != nil {
		return nil, "", fmt.Errorf("load the Owner key for the sign-in site: %w", err)
	}
	encoded, err := foundation.EncodeSignInOwnerKey(key.Public())
	if err != nil {
		return nil, "", err
	}
	identity["signInOwnerKey"] = encoded
	document["identity"] = identity
	candidate, err := json.Marshal(document)
	if err != nil {
		return nil, "", err
	}
	result, err := stackspecintent.Persist(stackspecintent.Request{
		WorkspaceRoot: wd, SpecPath: specPath, Candidate: candidate, ExpectedSpecHash: specHash,
		BuildVersion: version, Authority: authority,
	})
	if err != nil {
		return nil, "", fmt.Errorf("pin the key-bound sign-in site in the StackSpec: %w", err)
	}
	site, err := foundation.SignInSiteForEncodedOwnerKey(encoded)
	if err != nil {
		return nil, "", err
	}
	return result.Canonical, site, nil
}

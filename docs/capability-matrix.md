# EnMaaS CLI capability matrix

The [CLI reference](cli-reference.md) lists all 26 operational commands, including the standalone registry and
their endpoint and credential requirements. Each live result below applies
to its tested artifacts and configuration.

## Current engineering profiles

| Profile | Command coverage | Tested configuration |
|---|---|---|
| Standalone RHEL 9.8 x86_64 under QEMU | **23/23 live** | CLI `e7168bf`, Mini #90 candidate `07e361a1`, source-built PriceTag #175 candidate `da6bdfd9`, rootless Podman and SELinux enforcing. The compiled CLI exercised all three catalog commands, scoped account and key lifecycle, quota, usage and policy. |
| Authenticated OpenShift 4.21.16, native AMD64 | **22/22 applicable** | CLI `593b3d30`, Helm #6 transport candidate `dd3c0681` with the outbound header fix and strict enforcement configuration. Authenticated `models gateway` and scoped `models list` passed. Anonymous `models public` is unavailable on the authenticated-only origin. |
| OpenShift with separate anonymous inventory, same native platform | **23/23 consolidated** | Same authenticated profile with a temporary inventory-only HTTPS origin. The acceptance combines 13 native passes, four focused native retests with retained full-contract evidence, and six unchanged inherited contracts. The test overlay exposed only approved synthetic inventory and is outside the chart and its defaults. |

Standalone qualification used the candidate application images and a
synthetic provider. A separate focused run verified Mini's stock automatic
source installation and scoped PriceTag catalog access using a test-only PriceTag
selection. Production image selection and native AMD64 RHEL qualification
remain release gates.

The OpenShift profile verified internal MaaS HTTPS, restricted-v2 admission,
key revocation, usage accounting, provider credential isolation, model
denial (HTTP 403) and quota denial (HTTP 429) before provider dispatch. The
[qualified Helm configuration](https://github.com/redhat-et/enmaas-helm/blob/6ccaea8934aa9531d7950ea049fa0dd792f9c4b4/README.md#verified-internal-maas-https)
uses an operator-provided serving Secret and CA-only ConfigMap, PriceTag
`modelAccessEnforcement: enforce` and Praxis `modelPolicyCheck: true`,
`modelPolicyFailOpen: false` and `failOpen: false`. This opts in to TLS, enforcement and fail-closed behavior. The model-policy
check already defaults to enabled. Use compatible images and select an
availability policy appropriate to the deployment. The consolidated [Helm PR #6](https://github.com/redhat-et/enmaas-helm/pull/6)
is a review candidate.

Catalog entries describe advertised inventory. Inference still requires the
deployment's recipient authentication, model entitlement and quota checks.
Deployments that expose anonymous inventory should use a dedicated HTTPS
origin with an approved inventory and no inference or management routes.

## Published Mini live profile (2026-12-08)

CLI `e7168bf` ran on RHEL 9.8 against Mini `ad35641` with published
PriceTag and an OpenAI-compatible provider. The disposable deployment used
the Helm `ddbe7fe` image pins: Praxis `240bcdaa…`, MaaS `cadfb155…`
and PriceTag `2b158902…`. See the [endpoint setup](cli-reference.md#standalone-mini-profile).

| Commands | Recorded result |
|---|---|
| `health`, `ready` | Live over a loopback forward to PriceTag, without a bearer. |
| `keys config` | Live over verified MaaS HTTPS. The deployment reported a 90-day maximum and a 1-hour ephemeral maximum. |
| `keys list`, `keys get`, `keys create`, `keys revoke`, `keys validate` | Live. Verified tracked key visibility, metadata, one-time delivery, exact-ID revocation, and resolved key identity, groups and tenant. |
| `models public`, `models gateway` | Live. Anonymous inventory and the recipient-key invocation each returned the catalog. The public endpoint also answered without a key. |
| `quota me` | Live. The recipient's session reflected real provider spend. The administrator key reported `exempt:false, enforced:true`. This view cannot establish an admission-time exemption. |
| `quota get`, `quota set` | Live with an administrator session. The default was restored afterward. |
| `users create/list/deactivate/reactivate`, `usage user/report`, `models list` | Configuration-dependent. PriceTag returned HTTP 503 because partner API authentication was unconfigured. |
| `policy decide` | Configuration-dependent. HTTP 401 without the policy bearer. |

An expiry above the MaaS maximum returned HTTP 400 and the CLI reported
creation as unconfirmed. Readback confirmed that no key was created. See
[key creation recovery](cli-reference.md#enmaas-keys-create) before retrying.

## Historical evidence

The [earlier capability matrix](https://github.com/redhat-et/enmaas-cli/blob/593b3d30e65a4c2597ffefd81ae0d997f52a54fa/docs/capability-matrix.md)
keeps the per-command distinction between live CLI, raw endpoint,
source-verified, offline fixture, configuration-dependent and unsupported
results for the following profiles.

| Profile | Material result or limit |
|---|---|
| Historical shared OpenShift | Live account and direct-key operations. Image digest-to-source provenance remains unresolved. |
| Isolated source-verified OpenShift | 18/18 partner lifecycle criteria with a mock provider. The reported criteria include independent backend checks alongside compiled CLI commands. |
| Source-built ARM64 RHEL | 18/18 standalone lifecycle criteria on Mini `8a5ccf78`, MaaS `6ac4c80e` and PriceTag `e4ba826d`. Dedicated usage-report reads remained source-verified on this profile. |
| Earlier published AMD64 RHEL | Under emulation, 17/18 on PriceTag `ce9c6c51` without the recipient quota summary route, and 18/18 on `b1c5ce0e` with it. Older pins lacked token-quota writes. Their live direct revocation covered the installer bootstrap key. |
| Historical installer-default image set | The gateway image could not be retrieved. That tuple remains unqualified. |

## Release qualification

Engineering results carry forward only where source, images, deployment
configuration and affected contracts match. Developer Preview and Technology
Preview still require approved shipping artifacts, provenance and
distribution, supported architectures, the operator's TLS and policy
settings, any public-inventory decision, and final qualification of the
approved RHEL and OpenShift profiles.

Older Go MaaS candidates lacked managed bulk revocation. An earlier
OpenShift profile verified the corrected Go MaaS `cadfb155…` image with
PriceTag `e3984676…`, including dry run, revocation of owned keys and continued
unrelated-user access. Partial failures and issuance compensation were
outside that successful sweep. Verify the selected backend supports the
intended [offboarding workflow](onboarding.md#offboard-and-verify-revocation).
Check PriceTag capabilities and credentials before relying on usage,
catalog, policy or quota routes. The selected release also needs a
disposition for [unconfirmed compensating revocation](onboarding.md#failure-recovery)
after a failed issuance-tracking write.

## Standalone registry qualification

The three registry commands bring the operational total to 26. The completed
RHEL evaluation used the repaired candidate profile at Mini `fad55f5`. This
result is separate from the historical profiles linked above, which were not
retested with the new registry. It establishes the tested evaluation scope;
it does not establish production readiness or OpenShift qualification.

The current coordinated registry source is [Mini `893ab56`](https://github.com/redhat-et/single-server-ai-gw/tree/893ab56c3481a34c483dae8ad79846704df943d2), merged through Mini #88 on 2026-12-17. The command routes and eight-field definition remain compatible. That source pin does not extend the earlier live evaluation to the later HTTPS transport or production certificate renewal.

| # | Command | Repaired RHEL evaluation candidate | Offline coverage |
|---|---|---|---|
| 24 | `models register` | **LV** — compiled CLI registration succeeded through the real registry, authenticated GPU backend probe and gateway activation. | OF |
| 25 | `models registered` | **LV** — fresh compiled CLI returned the exact empty registry catalog before registration. | OF |
| 26 | `models unregister` | **LV** — compiled CLI removal succeeded in the CLI/UI lifecycle using a slash-containing model ID. | OF |

These results were reported by the live qualification operator on 2026-12-02.
The registry was reached through an SSH tunnel to its RHEL loopback listener
on port 18088 using the separate root operator bearer. Independent registry
checks returned 401 for anonymous and invalid authentication, 200 for the
valid operator, and 403 for a foreign Origin.

The completed evidence covers:

- CLI registration and removal, UI re-addition, update and removal, and CLI
  re-addition, all using a slash-containing model ID. Registrations persisted
  across a registry restart.
- All 20 gateway checks: ordinary-key Chat, streaming and Responses answers
  with usage; authentication failures with 401; unknown-alias and header
  denials; Messages denial for the OpenAI-only backend; and preservation of
  both existing mock backends. Direct GPU Chat and Responses usage and
  invalid-backend-key rejection with 401 also passed.
- Immutable GPU ledger cost evidence agreeing with the actual quota API.
- Rejection of an unserved upstream model without configuration changes.
- Injected activation failure restoring the real configuration files, their
  permissions and the previous price, with no pending transactions.

The live served model was `qwen3.8-27b-int4`, registered under the public ID
`local/qwen3.8-27b-int4`. The results apply to this repaired evaluation
candidate and the tested lifecycle and failure paths. They do not extend to
other deployment profiles, production qualification or OpenShift.

The verified contract uses HTTP backend origins at allowlisted RFC1918 IPv4
addresses and ports, preconfigured credential aliases matching
`^[a-z][a-z0-9_-]{0,31}$`, and prices from 0 through 999999.9999 with at most
four decimal places. The input rate is flat across all input, including cache.
Use `--timeout 3m` for registration and removal. The CLI sends exactly eight
definition fields and resolves neither backend secrets nor cache price fields.
See [registry command reference](cli-reference.md#enmaas-models-register).
All three registry commands require verified HTTPS, including loopback SSH tunnels. Offline/compiled fixtures cover this contract; the historical live results above used the earlier HTTP transport and do not qualify the new TLS deployment. Use the installation-specific public registry certificate with `--ca-file`; no generic TLS bypass is supported. No fresh AWS/RHEL upgrade or production certificate renewal is claimed here.

Mini `893ab56` advertises a public, static deployment-wide model catalog. Its root registry inventory and global upstream-model allowlist do not implement recipient-specific catalog filtering or model entitlements. The CLI displays the server's response; supplying a recipient key does not establish that the server validated it on this public route. Principal-aware model-catalog enforcement remains separate work from registration and must be qualified alongside server-side inference authorization. See the coordinated [operator guide in docs #2](https://github.com/redhat-et/enmaas-docs/pull/2).

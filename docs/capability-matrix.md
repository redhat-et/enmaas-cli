# EnMaaS CLI capability matrix

The [CLI reference](cli-reference.md) lists all 23 operational commands and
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

# EnMaaS CLI capability matrix

This matrix covers all 26 operational commands, including the standalone registry. It
separates historical live results from draft release profiles. See the [CLI reference](cli-reference.md)
for endpoint and credential requirements and the [testing guide](testing.md)
for offline acceptance.

## Classification legend

| Code | Meaning |
|---|---|
| **LV** | Live-verified — the compiled CLI executed the command against the running profile, with a recorded PASS. |
| **raw LV** | The endpoint was live-verified by an independent raw request, not by the CLI. |
| **SV** | Source-verified — endpoint, method, authentication and response shape verified against the pinned service source; not executed live on that profile. |
| **OF** | Offline-fixture-verified — CLI behavior verified against `httptest`/functional fixtures encoding the verified contract. Recorded separately from live profile results. |
| **UQ** | Unqualified live — the applicable live CLI result was not established on that profile. `SV+UQ` marks a known source contract with an outstanding live result. |
| **CD** | Configuration-dependent — the revision supports the operation, but the profile's configuration does not provide what the request needs (typically an endpoint-specific secret); the endpoint fails closed until configured. |
| **UNS** | Unsupported — the pinned revision does not register the route, or the request cannot be served in that deployment shape. |

## Previously qualified deployment profiles

The profile numbers apply to the historical command matrix below. A lifecycle
result includes independent backend checks where the workflow calls for them.

| # | Profile | Scope and result |
|---|---|---|
| 1 | Historical shared OpenShift | Live account and direct-key workflows without managed keys. Digest-to-source provenance is unresolved. |
| 2 | Isolated source-verified OpenShift | **18/18** partner-managed lifecycle on the recorded source pins, with a mock provider. |
| 3 | Source-built RHEL ARM64 | **18/18** standalone management lifecycle, rootless Podman and Mini installer `8a5ccf78`, MaaS `6ac4c80e` and PriceTag `e4ba826d`. |
| 4 | Original published RHEL AMD64 fallback | **17/18** with published MaaS, PriceTag `ce9c6c51` and an approved alternative gateway image on emulated AMD64. The recipient quota-summary route was absent. |
| 5 | Revised published quota-capable AMD64 | **18/18** with the same MaaS and gateway pins and PriceTag `b1c5ce0e`. The recipient's quota and spend reconciled. |
| 6 | Historical installer-default Published Mini | **Unqualified**. The default gateway image could not be retrieved for the historical run. |

## Command matrix

Every command has offline coverage. The cells report profile-specific
live and source evidence.

| # | Command | 1 Hist. OpenShift | 2 Isol. OpenShift | 3 ARM64 source | 4 AMD64 fallback | 5 Revised AMD64 | 6 Default Pub. Mini |
|---|---|---|---|---|---|---|---|
| 1 | `health` | LV | LV | LV | LV | raw LV, CLI UQ | SV |
| 2 | `ready` | LV | LV | LV | LV | raw LV, CLI UQ | SV |
| 3 | `keys create` | LV | UQ | LV | SV+UQ | SV+UQ | SV |
| 4 | `keys list` | LV | UQ | LV | LV | LV | SV |
| 5 | `keys get` | LV | UQ | LV | LV | LV | SV |
| 6 | `keys revoke` | LV | UQ | LV | LV (bootstrap) | LV (bootstrap) | SV |
| 7 | `keys config` | LV | UQ | SV+UQ | LV | LV | SV |
| 8 | `keys validate` | LV | UQ | LV | LV | LV | SV |
| 9 | `usage user` | LV | UQ | SV+UQ | CD | CD+UQ | CD |
| 10 | `usage report` | LV | UQ | SV+UQ | CD | CD+UQ | CD |
| 11 | `models list` | LV | UQ | UNS | UNS | UQ (not in the mock gateway profile) | UNS |
| 12 | `models public` | UQ | LV | LV | LV | LV | SV |
| 13 | `policy decide` | LV | UQ | LV (enforcement configured) | UNS | UNS | UNS |
| 14 | `users create` | LV | LV | SV+UQ | CD | CD+UQ | CD |
| 15 | `users list` | LV | UQ | SV+UQ | CD | CD+UQ | CD |
| 16 | `users bulk-create` | LV | UQ | SV+UQ | CD | CD+UQ | CD |
| 17 | `users provision` | CD | UQ | LV | LV | LV | CD |
| 18 | `users deactivate` | LV | LV | SV+UQ | CD | CD+UQ | CD |
| 19 | `users reactivate` | LV | UQ | SV+UQ | CD | CD+UQ | CD |
| 20 | `quota me` | LV | LV | LV | UNS | LV | UNS |
| 21 | `quota get` | LV (incl. 5.3C administrator success) | UQ | SV+UQ | LV | LV | SV+UQ |
| 22 | `quota set` | SV+UQ | UQ | SV+UQ | SV+UQ USD/bool; UNS token | SV+UQ USD/bool; UNS token | SV+UQ USD/bool; UNS token |
| 23 | `models gateway` | UQ | UQ | UQ | UQ | UQ | UQ |

## Standalone registry qualification

The three registry commands bring the operational total to 26. The completed
RHEL evaluation used the repaired candidate profile at Mini `fad55f5`. This
result is separate from the six historical profiles above, which were not
retested with the new registry. It establishes the tested evaluation scope;
it does not establish production readiness or OpenShift qualification.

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
No live result is claimed for the client's optional HTTPS registry transport;
its custom-CA behavior has offline coverage.

## How to use the recorded evidence

- Isolated OpenShift verified `health`, `ready`, `models public`,
  `users create`, `users deactivate` and `quota me` through the CLI. The
  remaining lifecycle criteria use independent backend and MaaS checks.
  Historical shared OpenShift results have a separate evidence scope.
- The revised AMD64 health endpoints were checked by raw request. On both
  published AMD64 profiles, managed issuance and revocation established the
  recipient lifecycle. Direct `keys revoke` evidence there covers the
  installer bootstrap key.
- Ledger reconciliation on ARM64 and the AMD64 fallback proves usage
  attribution for the observed events. The dedicated usage-report commands
  need their own endpoint and credential qualification.
- `models public` shows the gateway's configured public catalog. `models list`
  reads PriceTag's separate catalog route where it is available.
  `models gateway` reads the authenticated Praxis catalog. Each catalog lists
  advertised models. Verify inference entitlement separately.
- Historical bulk-creation evidence is account-only. The optional synthetic
  key creation has offline coverage. See the [onboarding runbook](onboarding.md)
  for real-user issuance.
- The historical OpenShift administrator quota read succeeded. Non-admin
  denial is a separate negative control. `quota set` has offline
  confirmation coverage. Live global writes remain unqualified, and the
  two older published pins lack the token policy update field.

## Release qualification

Newer candidate evaluations are separate from historical Mini and OpenShift
profiles. Release owners still need to select the exact RHEL and Helm
configurations.

- **Published Python MaaS on RHEL** — preliminary engineering qualification
  recorded **17/18** with default PriceTag and **18/18** with the separately
  pinned quota-capable alternate. Default PriceTag lacks the recipient
  quota-summary route. The alternate's provenance and approval are release
  dependencies. Its result applies to the alternate image.
- **Red Hat ET Go MaaS candidate** — the inspected candidate lacks managed
  bulk revocation. Selecting it requires a supported offboarding contract
  and an approved Mini startup and migration path. Earlier Go-based results
  apply to their own pins.
- **Exact-stack Helm** — remains unqualified. The authenticated Praxis
  catalog contract for `models gateway` is source-verified at `b66956d6`
  and the CLI is verified with offline fixtures. Preliminary Helm evidence
  and local inference-contract checks have separate scope. The paired live
  R2B retest remains on hold.
- **PriceTag F1** — failed issuance tracking can leave compensating
  revocation unconfirmed. The separately reviewed backend mitigation
  remains an open release disposition. There is no verified deployment of
  that mitigation on the selected release stack. See
  [failure recovery](onboarding.md#failure-recovery).
- **Dev Preview and Technology Preview** — engineering acceptance covers
  demonstrated operations and offline hardening. Official delivery depends
  on approval of the exact backend bill of materials, artifact provenance,
  distribution ownership, supported architectures, lifecycle scope and
  release-profile qualification. An approved live global quota write, if
  required for release scope, needs independent readback and restoration.

Detailed qualification receipts remain in the private engineering record.
Retain each result with its original revision and exact deployment pins.

The registry security follow-up now requires verified HTTPS for all three commands, including loopback SSH tunnels. Updated offline/compiled fixtures cover this contract; the historical live results above used the earlier HTTP transport and do not qualify the new TLS deployment. Use the installation-specific public registry certificate with `--ca-file`; no generic TLS bypass is supported.

# EnMaaS CLI capability matrix

This matrix covers all 23 operational commands on the Praxis branch. It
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

## Published Mini live profile (2026-12-08)

A compiled CLI at `e7168bf` was executed against Mini `ad35641` with its
published-image PriceTag profile on RHEL 9.8 and a real OpenAI-compatible
provider. The instance was disposable and terminated after the run. Praxis,
MaaS and metering digests matched the Helm `ddbe7fe` pins:
`240bcdaa…` (Praxis), `cadfb155…` (`enmaas-api`) and `2b158902…`
(`pricetag-metering`).

| Command | Result | Endpoint and note |
|---|---|---|
| `health`, `ready` | **LV** | Metering over a loopback forward; no bearer |
| `keys config` | **LV** | MaaS HTTPS + CA; 90-day maximum, 1-hour ephemeral maximum |
| `keys list` | **LV** | Shows the recipient's tracked keys and status |
| `keys create` | **LV** | One-time value returned; revocable through the CLI |
| `keys get`, `keys revoke` | **LV** | Metadata read and exact-ID revocation both confirmed |
| `keys validate` | **LV** | Returned identity, groups and tenant for a real key |
| `models public` | **LV** | Anonymous gateway catalog |
| `models gateway` | **LV** | Authenticated Praxis catalog with the recipient key |
| `quota me` | **LV** | Gateway session; reflected the test request's real spend |
| `quota get`, `quota set` | **LV** | Administrator session; the default was restored after the check |
| `users create`, `users list`, `users deactivate`, `users reactivate` | **CD** | `503 partner API authentication is not configured` |
| `usage user`, `usage report` | **CD** | Same partner-API configuration gap |
| `models list` | **CD** | Same partner-API configuration gap |
| `policy decide` | **CD** | `401 unauthorized`; the profile exposes no policy bearer |

Two behavior notes from the run:

- `keys create` with an expiry above the backend maximum returned a
  deterministic `400`, but the CLI reported
  `key creation outcome could not be confirmed`. Listing keys confirmed that
  no key was created. Reconciliation before retrying is still the correct
  sequence.
- `quota me` for the `admin` key reported `exempt:false, enforced:true`, so the
  quota view does not demonstrate an admission-time administrator exemption.

This profile is a configuration qualification, not a new release baseline.
Repeat it for each exact RHEL/Helm configuration and image set.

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

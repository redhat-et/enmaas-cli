# Real-user onboarding and credential delivery

Use an approved managed issuance workflow for real users. The CLI creates or
provisions accounts and verifies key state. Managed key issuance and managed
revocation use the approved deployment interfaces. Confirm support on the
selected [deployment profile](capability-matrix.md) before onboarding anyone.

## Choose a workflow

Use the service endpoint and credential listed in the
[CLI reference](cli-reference.md#authentication-and-servers). Keep managed
issuance on approved private or authenticated operator interfaces. Use an
approved private PriceTag endpoint for CLI bearer operations or the
authorized dashboard session where the workflow supports it. Keep internal
validation endpoints private.

### Partner-managed accounts

1. Choose and record a stable partner UUID and verify it is unused. Create the
   account individually using the partner user-management credential.

   ```sh
   ENMAAS_TOKEN="$PARTNER_USER_TOKEN" enmaas --server "$METERING_URL" \
     users create --user-id "$PARTNER_USER_UUID" --email user@example.com \
     --first-name Given --last-name Family --json
   ```

2. Read back the UUID, tags and active state. The email tag is the canonical
   login for key ownership and usage attribution.
3. Use the approved partner issuance interface for `POST /api/v1/users/{id}/keys`.
   It uses the partner user-management bearer and a configured partner key
   group. Use a unique key name of up to 128 characters. The handler mints the
   key under the canonical login and stores the tracked key ID in PriceTag.
   Partner issuance uses the MaaS default expiry. Verify the actual expiry in
   key metadata.

### Standalone management accounts

1. Provision or update the management login with the dedicated management
   credential, then verify the subject, role and active state.

   ```sh
   ENMAAS_TOKEN="$MANAGEMENT_API_TOKEN" enmaas --server "$METERING_URL" \
     users provision --subject "$LOGIN_SUBJECT" --name "$DISPLAY_NAME" \
     --role user --active=true --json
   ```

2. Issue a key for the active account through the approved management
   interface at `/api/v1/management/keys`. On the qualified Mini dashboard
   this is **Administration → User keys → Issue onboarding key**. The
   supported interface requires the management bearer or an authorized
   super-admin session. Set an explicit finite lifetime and verify the issued
   key's expiry. Issuance adds a key. The user's personal API keys page is a
   separate workflow.

## Deliver the credential and verify attribution

Capture the one-time secret directly into an owner-only file, such as a
temporary file with mode `0600`. Deliver it through an approved channel
restricted to the verified recipient, then remove the issuer-side copy after
confirmed delivery. Keep secrets out of commands, terminal transcripts, logs
and evidence. Record the stable account ID, canonical login, key ID, key name
and expiry without recording the secret. Ensure cleanup still runs when an
expected nonzero process status occurs.

Usage and quota follow the canonical login. An empty usage result can be
legitimate before inference. When qualifying attribution, reconcile the
recipient's usage or quota with an independently verified usage event. Check
the [capability matrix](capability-matrix.md#historical-evidence) for
profiles where the recipient summary route is missing.

## Offboard and verify revocation

- **Partner-managed** — run `users deactivate ID` through the approved
  partner interface. The verified contract soft-disables the account and
  revokes its active tracked keys. Read back explicit `active: false` and
  resolve any revocation-pending state. Directly issued keys need separate
  lifecycle management.
- **Standalone management** — suspend the login with `users provision --subject
  "$LOGIN_SUBJECT" --name "$DISPLAY_NAME" --active=false` and revoke keys through the approved
  `/api/v1/management/key-revocations` interface. The qualified contract can
  revoke all keys per login attached to the stable identity, including direct
  MaaS keys, even after suspension. Verify scope before use. The verified
  handler supports a dry run and can report partial upstream failures.
  Confirm bulk revocation on the selected MaaS backend before relying on this
  flow. If only direct revocation is supported, reconcile the owned key IDs
  and explicitly revoke them through the approved MaaS endpoint.

Read the exact key ID back from MaaS to confirm revoked metadata. An audit
record alone may leave the issuance tracking timestamp unset. If an approved
operator still holds the secret, use `enmaas keys validate --key-file "$KEY_FILE"`
and require explicit `valid=false`. Keep metadata verification and
secret-based validity evidence distinct.

## Failure recovery

- **Unconfirmed account or key mutation** — reconcile the exact requested
  account UUID or subject, canonical login, unique key name and ID before
  retrying. Verify ownership before cleanup.
- **Failed delivery after confirmed direct creation** — follow the
  [key-creation recovery guidance](cli-reference.md#enmaas-keys-create).
  Bytes may have reached the destination before output failed. If the
  one-time secret cannot be recovered through the approved delivery path,
  reconcile and revoke the exact key, independently verify revocation, and
  then issue a replacement. Remove any issuer-side copy.
- **Lost or undeliverable credential after confirmed managed issuance** —
  if the one-time credential is lost or cannot be delivered securely,
  reconcile the owner and exact issued key using the account UUID or subject,
  canonical login, key name and key ID. Revoke the affected key through the
  approved management interface and independently verify revocation. Remove
  any remaining issuer-side copy. Issue a replacement only after reconciliation
  and verified revocation.
- **Unconfirmed compensating revocation** — tracking failure can leave
  a minted key active or its revocation unconfirmed even when the backend
  response suggests retrying. Treat the key as potentially live. Reconcile
  the exact name, owner and ID, and escalate an unresolved key to the
  deployment operator before replacement. The reviewed backend mitigation
  still needs disposition on the exact release pins.
- **Pending deactivation or revocation** — a 500 or 502 can follow partial
  completion. Check the actual account and key states before any bounded
  operator-authorized retry. The verified backend rejects reactivation with
  HTTP 409 while revocation is pending.

## Direct and synthetic issuance

`keys create` is direct MaaS administration. Plan explicit revocation for
those credentials. `users bulk-create --create-keys` generates user-owned keys
through the partner user API, with server-selected groups and expiry and tracked
revocation on deactivation. It discards the one-time values and reports only
aggregate counts. Use the managed workflow above for recipient credential delivery.

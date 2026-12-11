# VersityGW

The WebUI signs in with an OIDC provider. The standalone IAM service exchanges
the ID token for temporary credentials of an IAM role, which the S3 gateway
enforces. Apps sign in with the access keys of their own IAM users instead.

## IAM

[`configs/versitygw/`](../../configs/versitygw/) holds complete permissions
policies: `role-policy.json` for the WebUI's role, and `users/<name>.json` for
the IAM user `<name>`. Members of the provider's group may assume the role.
[The Compose fragment](../../apps/versitygw.yml) names both, and its
`versitygw-iam-init` applies the provider, role and users on every `up`. The
gateway does not start if it fails, so read its logs after a change.

Change IAM in Git, not in the WebUI: the next `up` overwrites it. Renaming the
role or removing a user file leaves the old one behind, so delete it on the
WebUI's IAM pages. If the IAM data mount is lost, the next `up` recreates the
provider, role and users, but their access keys must be recreated.

### App access keys

IAM generates an access key's secret once and cannot import one, so keys stay
out of Git. After the next `up` creates a user, create its access key on the
WebUI's IAM Users page. Store the pair in the vault fields that the app's host
maps in [`ansible/host_vars/`](../../ansible/host_vars/), then deploy that host.
To rotate a key, create a second one, update the vault and deploy, then delete
the old key.

### Why not OpenTofu

The AWS provider's `aws_iam_openid_connect_provider` and `aws_iam_role_policy`
work against the IAM service, but `aws_iam_role` does not: every read calls
`ListAttachedRolePolicies`, which VersityGW does not implement. Root
credentials do not help, because the action is missing, not denied. Without
the role, its trust policy could not be managed in Git, so the init job applies
everything with the AWS CLI. Switch once VersityGW implements that action. The
policy files are already the documents OpenTofu's policy resources take.

## OIDC provider

Any OIDC provider, such as Keycloak, works. To switch, replace the issuer URLs,
sign-in label and group in the Compose fragment. The provider needs:

- A public PKCE client whose sign-in and logout redirect URI is the one in the
  Compose fragment, including the trailing slash. Store its client ID in the
  vault item mapped in
  [`ansible/host_vars/nas.yml`](../../ansible/host_vars/nas.yml).
- The group named in the Compose fragment, with access to the client limited
  to it.
- A `groups` scope that puts the user's groups in the `groups` claim.

Check the `groups` claim in a test user's ID token. Users sign in again after a
group change.

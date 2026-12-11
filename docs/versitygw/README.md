# VersityGW

The WebUI signs in with an OIDC provider. The standalone IAM service exchanges
the ID token for temporary credentials of an IAM role, which the S3 gateway
enforces.

## IAM role

[`configs/versitygw/role-policy.json`](../../configs/versitygw/role-policy.json)
is the complete permissions policy of the WebUI's role. Members of the
provider's group may assume it. [The Compose fragment](../../apps/versitygw.yml)
names both, and its `versitygw-iam-init` applies the provider and role on every
`up`. The gateway does not start if it fails, so read its logs after a change.

Change the role in Git, not in the WebUI: the next `up` overwrites it.
Renaming the role leaves the old one behind, so delete it on the WebUI's IAM
Roles page. If the IAM data mount is lost, the next `up` recreates the provider
and role, but IAM users and their access keys must be recreated.

### Why not OpenTofu

The AWS provider's `aws_iam_openid_connect_provider` and `aws_iam_role_policy`
work against the IAM service, but `aws_iam_role` does not: every read calls
`ListAttachedRolePolicies`, which VersityGW does not implement. Root
credentials do not help, because the action is missing, not denied. Without
the role, its trust policy could not be managed in Git, so the init job applies
everything with the AWS CLI. Switch once VersityGW implements that action. The
policy file is already the document `aws_iam_role_policy` takes.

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

#!/usr/bin/env bash
# Applies the WebUI's OIDC settings and /config to the standalone IAM service.
# /config/role-policy.json is the complete permissions policy of the WebUI's
# role, which members of the provider's group ROLE_GROUP may assume.
# Each /config/users/<name>.json is the complete permissions policy of IAM user <name>.
set -euo pipefail
shopt -s nullglob

# Makes $3 the only inline policy of IAM $1 (role or user) $2.
apply_policy() {
  local kind=$1 name=$2 file=$3 policy
  aws iam "put-$kind-policy" "--$kind-name" "$name" --policy-name "$name" --policy-document "file://$file"
  for policy in $(aws iam "list-$kind-policies" "--$kind-name" "$name" --query PolicyNames --output text); do
    [[ $policy == "$name" ]] || aws iam "delete-$kind-policy" "--$kind-name" "$name" --policy-name "$policy"
  done
  echo "Applied $kind $name"
}

role=${VGW_WEBUI_OIDC_ROLE_ARN##*/}
issuer=${VGW_WEBUI_OIDC_ISSUER#https://}
provider=${VGW_WEBUI_OIDC_ROLE_ARN%:role/*}:oidc-provider/$issuer

if aws iam get-open-id-connect-provider --open-id-connect-provider-arn "$provider" >/dev/null 2>&1; then
  aws iam add-client-id-to-open-id-connect-provider --open-id-connect-provider-arn "$provider" --client-id "$VGW_WEBUI_OIDC_CLIENT_ID"
else
  aws iam create-open-id-connect-provider --url "$VGW_WEBUI_OIDC_ISSUER" --client-id-list "$VGW_WEBUI_OIDC_CLIENT_ID" >/dev/null
fi

trust=$(jq -cn --arg provider "$provider" --arg issuer "$issuer" --arg aud "$VGW_WEBUI_OIDC_CLIENT_ID" --arg group "$ROLE_GROUP" '{
  Version: "2012-10-17",
  Statement: [{
    Effect: "Allow",
    Principal: {Federated: $provider},
    Action: "sts:AssumeRoleWithWebIdentity",
    Condition: {
      StringEquals: {"\($issuer):aud": $aud},
      "ForAnyValue:StringEquals": {"\($issuer):groups": $group}
    }
  }]
}')

if aws iam get-role --role-name "$role" >/dev/null 2>&1; then
  aws iam update-assume-role-policy --role-name "$role" --policy-document "$trust"
else
  aws iam create-role --role-name "$role" --assume-role-policy-document "$trust" >/dev/null
fi
apply_policy role "$role" /config/role-policy.json

for file in /config/users/*.json; do
  user=$(basename "$file" .json)
  aws iam get-user --user-name "$user" >/dev/null 2>&1 || aws iam create-user --user-name "$user" >/dev/null
  apply_policy user "$user" "$file"
done

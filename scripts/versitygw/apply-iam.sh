#!/usr/bin/env bash
# Applies the WebUI's OIDC settings to the standalone IAM service.
# /role-policy.json is the complete permissions policy of the WebUI's role,
# which members of the provider's group ROLE_GROUP may assume.
set -euo pipefail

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
aws iam put-role-policy --role-name "$role" --policy-name "$role" --policy-document file:///role-policy.json
for policy in $(aws iam list-role-policies --role-name "$role" --query PolicyNames --output text); do
  [[ $policy == "$role" ]] || aws iam delete-role-policy --role-name "$role" --policy-name "$policy"
done
echo "Applied role $role"

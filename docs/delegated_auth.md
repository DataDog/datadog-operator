# Cloud identity (delegated) authentication

The Datadog Operator can authenticate to the Datadog API with its workload identity instead of a Datadog application key. Two identity providers are supported:

- [**AWS IAM role**](#aws-iam-role) (`aws`, the default), on EKS.
- [**Custom OIDC**](#custom-oidc-kubernetes-service-account-token) (`oidc`), with a Kubernetes service account token. This works on any cluster whose service account issuer Datadog can reach, such as AKS, GKE or a self-managed cluster.

## Scope

Delegated authentication applies to the controllers that manage Datadog resources through the API:

- `DatadogMonitor`
- `DatadogSLO`
- `DatadogDashboard`
- `DatadogGenericResource`

In this mode those controllers do not need `DD_APP_KEY`.

`DD_API_KEY` is still used for intake. Intake covers Operator metrics and events, Remote Configuration, and metadata. The `DatadogAgent` credentials are not affected.

## Environment variables

Set these environment variables on the Operator deployment. They use the same names as the Datadog Agent `delegated_auth` settings.

| Variable | Required | Description |
|---|---|---|
| `DD_DELEGATED_AUTH_ORG_UUID` | yes | UUID of the Datadog organization. Setting it enables delegated authentication. |
| `DD_DELEGATED_AUTH_PROVIDER` | no | Identity provider: `aws` (the default) or `oidc`. |
| `DD_DELEGATED_AUTH_AWS_REGION` | no | `aws` only. Region of the STS endpoint used in the identity proof. Defaults to the region resolved by the AWS SDK. EKS Pod Identity sets `AWS_REGION` automatically. Without any region, `us-east-1` is used. |
| `DD_DELEGATED_AUTH_OIDC_TOKEN_FILE` | with `oidc` | Path of the OIDC token file, for example a projected service account token. |
| `DD_SITE` / `DD_URL` | no | Datadog site. The token is requested from the same site as the API calls. |
| `DD_API_KEY` | yes | Still required for intake. |

If the configuration is invalid, for example an unsupported provider or `oidc` without a token file, the Operator logs an error and falls back to API and application keys.

## AWS IAM role

The Operator can authenticate with its **AWS IAM role**. This works with:

- [EKS Pod Identity][1]
- [IAM Roles for Service Accounts (IRSA)][2]
- Other sources of temporary AWS credentials, such as assumed roles and instance profiles

Static IAM user keys are not supported, because the identity proof requires a session token.

The flow works like this:

1. The Operator resolves AWS credentials for its pod through the AWS SDK default chain.
2. It signs an STS `GetCallerIdentity` request with those credentials. The signature proves its identity and is bound to your Datadog org UUID.
3. It sends that proof to `/api/v2/delegated-token` on your Datadog site.
4. Datadog verifies the proof with AWS STS. It looks up the Datadog identity linked to the IAM role and returns a short-lived access token.
5. The Operator sends the token as a `Bearer` token. It caches the token and renews it two minutes before it expires. If renewal fails, the Operator keeps using the current token until it expires. If Datadog rejects a token with `401 Unauthorized`, the Operator drops it and requests a new one on the next reconcile.

The role needs no IAM permission policies, only a trust policy that lets the Operator pod assume it. The signed `GetCallerIdentity` request is never sent to AWS by the Operator; Datadog sends it to STS to verify it.

The Operator still talks to AWS to obtain the role's credentials. With EKS Pod Identity, it calls the EKS Pod Identity Agent on the node. With IRSA, the AWS SDK calls STS `AssumeRoleWithWebIdentity`, so the Operator needs network access to STS.

### Setup

#### 1. Create the IAM role and associate it with the Operator service account

With EKS Pod Identity, the trust policy is:

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": { "Service": "pods.eks.amazonaws.com" },
    "Action": ["sts:AssumeRole", "sts:TagSession"]
  }]
}
```

The role needs no permission policies. Then associate it with the Operator service account:

```shell
aws eks create-pod-identity-association \
  --cluster-name <CLUSTER> \
  --namespace <OPERATOR_NAMESPACE> \
  --service-account <OPERATOR_SERVICE_ACCOUNT> \
  --role-arn arn:aws:iam::<ACCOUNT_ID>:role/<ROLE_NAME>
```

##### Using IRSA instead

IRSA needs a different trust policy. The trust policy above only allows EKS Pod Identity. For IRSA:

- The cluster needs an IAM OIDC identity provider.
- The role's trust policy must allow `sts:AssumeRoleWithWebIdentity` from that provider, scoped to the Operator's namespace and service account.
- The service account is annotated with `eks.amazonaws.com/role-arn: arn:aws:iam::<ACCOUNT_ID>:role/<ROLE_NAME>`.

Follow the AWS guide to [assign an IAM role to a Kubernetes service account][3] for the full steps.

#### 2. Link the IAM role to a Datadog identity

Create an identity mapping that links the role to the Datadog identity the Operator should act as. Follow the Datadog guide to [configure AWS identity mapping][4]. In Datadog, go to **Organization Settings** > **Workload Identity Federation** > **Identity Mappings**.

- **Prerequisites:** the AWS account must be added to the [Datadog AWS integration][5], and you need the `workload_identity_federation_config_read` and `workload_identity_federation_config_write` permissions.
- **AWS identity:** use the role's STS assumed-role ARN, not its IAM role ARN. Pods get a new session name every time, so end the ARN with a wildcard:
  ```
  arn:aws:sts::<ACCOUNT_ID>:assumed-role/<ROLE_NAME>/*
  ```
- **Datadog identity:** a service account is recommended. Give it the permissions the Operator needs, such as monitors, SLOs and dashboards write access.

Workload Identity Federation is not available on Datadog for Government sites.

If the role is not mapped, the token request fails. The error, including Datadog's explanation, appears in the Operator logs as `unable to get credentials`. The status of the `DatadogMonitor`, `DatadogSLO`, `DatadogDashboard` or `DatadogGenericResource` is not updated, and the reconcile is retried.

#### 3. Configure the Operator

Set the [environment variables](#environment-variables). For example, with the Helm chart:

```yaml
apiKeyExistingSecret: datadog-secret
env:
  - name: DD_DELEGATED_AUTH_ORG_UUID
    value: "<ORG_UUID>"
```

## Custom OIDC (Kubernetes service account token)

The Operator can authenticate with an OIDC token, typically a Kubernetes [projected service account token][6] issued for the Operator's service account. The flow works like this:

1. The kubelet writes a service account token with the audience `datadog/<ORG_UUID>` to a file in the Operator pod, and refreshes it before it expires.
2. The Operator reads the token file. It refuses to send the token unless its audience is exactly `datadog/<ORG_UUID>` and it has not expired.
3. It sends the token to `/api/v2/delegated-token` on your Datadog site.
4. Datadog verifies the token's signature with the cluster's OIDC issuer. It looks up the Datadog identity mapped to the token's subject and returns a short-lived access token.
5. The Operator sends the token as a `Bearer` token, and caches and renews it as with AWS: two minutes before it expires, keeping the current token if renewal fails, and dropping it on `401 Unauthorized`.

The Operator reads the token file on every exchange, so a token the kubelet has refreshed is picked up without a restart. A missing or unreadable token file fails the exchange in the same way as an unmapped identity: the reconcile is retried.

### Prerequisites

- Custom OIDC must be enabled for your Datadog organization. It is in Preview; contact [Datadog support][7] to request it.
- The cluster's service account issuer must be public: Datadog fetches its OIDC discovery document and signing keys. On AKS, enable the [OIDC issuer][8]; on GKE, use the cluster's issuer `https://container.googleapis.com/v1/projects/<PROJECT>/locations/<LOCATION>/clusters/<CLUSTER>`.
- You need the `workload_identity_federation_config_read` and `workload_identity_federation_config_write` permissions.

Workload Identity Federation is not available on Datadog for Government sites.

### Setup

#### 1. Register the cluster's OIDC issuer in Datadog

In Datadog, go to **Organization Settings** > **Workload Identity Federation** > **OIDC Providers**, and [register a provider][9] for the cluster:

- **Issuer URL:** the cluster's service account issuer. It must exactly match the token's `iss` claim.
- **Key discovery:** OIDC discovery from the issuer.
- **Org routing:** the org UUID in the token audience (`aud`).
- **Audiences:** `datadog/<ORG_UUID>`. The organization UUID is shown on the **Workload Identity Federation** page.

#### 2. Map the Operator service account to a Datadog identity

[Create a custom OIDC identity mapping][10] that references the provider and matches the token's subject, the Operator's Kubernetes service account:

```
system:serviceaccount:<OPERATOR_NAMESPACE>:<OPERATOR_SERVICE_ACCOUNT>
```

Map it to a Datadog service account with the permissions the Operator needs, such as monitors, SLOs and dashboards write access.

If the subject is not mapped, the token request fails. The error appears in the Operator logs as `unable to get credentials`, and the reconcile is retried.

#### 3. Configure the Operator

Mount a projected service account token with the audience `datadog/<ORG_UUID>`, and set the [environment variables](#environment-variables). For example, with the Helm chart:

```yaml
apiKeyExistingSecret: datadog-secret
env:
  - name: DD_DELEGATED_AUTH_ORG_UUID
    value: "<ORG_UUID>"
  - name: DD_DELEGATED_AUTH_PROVIDER
    value: oidc
  - name: DD_DELEGATED_AUTH_OIDC_TOKEN_FILE
    value: /var/run/secrets/datadog/token
volumes:
  - name: datadog-token
    projected:
      sources:
        - serviceAccountToken:
            audience: datadog/<ORG_UUID>
            expirationSeconds: 3600
            path: token
volumeMounts:
  - name: datadog-token
    mountPath: /var/run/secrets/datadog
    readOnly: true
```

The kubelet refreshes the token when it reaches 80% of `expirationSeconds`. This token is separate from the one the Operator uses for the Kubernetes API.

[1]: https://docs.aws.amazon.com/eks/latest/userguide/pod-identities.html
[2]: https://docs.aws.amazon.com/eks/latest/userguide/iam-roles-for-service-accounts.html
[3]: https://docs.aws.amazon.com/eks/latest/userguide/associate-service-account-role.html
[4]: https://docs.datadoghq.com/account_management/workload_identity_federation/#configure-aws-identity-mapping-in-datadog
[5]: https://docs.datadoghq.com/integrations/amazon_web_services/
[6]: https://kubernetes.io/docs/concepts/storage/projected-volumes/#serviceaccounttoken
[7]: https://docs.datadoghq.com/help/
[8]: https://learn.microsoft.com/azure/aks/use-oidc-issuer
[9]: https://docs.datadoghq.com/account_management/workload_identity_federation/#register-the-oidc-provider-in-datadog
[10]: https://docs.datadoghq.com/account_management/workload_identity_federation/#create-a-custom-oidc-mapping

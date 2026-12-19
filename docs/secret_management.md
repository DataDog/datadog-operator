# Secrets Management

The Datadog Operator can read API and application keys from [Kubernetes Secrets][4]. It can also use a secret backend to retrieve credentials and replace secret references in managed resources.

On AWS, the Operator can also replace its application key with its IAM role (EKS Pod Identity or IRSA). See [Cloud identity (delegated) authentication](delegated_auth.md) for more information.

## Setting up Secrets

Choose one of the following methods to set up Secrets:

### Configure plain credentials in the DatadogAgent resource

**This method is recommended for testing purposes only.**

Add your API and application keys to the `DatadogAgent` spec:

```yaml
apiVersion: datadoghq.com/v2alpha1
kind: DatadogAgent
metadata:
  name: datadog
spec:
  global:
    credentials:
      apiKey: <DATADOG_API_KEY>
      appKey: <DATADOG_APP_KEY>
  # ...
```

The credentials provided here are stored in a Secret created by the Operator. By properly setting the RBAC on the `DatadogAgent` CRD, you can limit who is able to see those credentials.

### Use Secret references

1. Create your Secrets:

   ```yaml
   apiVersion: v1
   kind: Secret
   metadata:
     name: datadog-api-secret
   data:
     api_key: <DATADOG_API_KEY>

   ---
   apiVersion: v1
   kind: Secret
   metadata:
     name: datadog-app-secret
   data:
     app_key: <DATADOG_APP_KEY>
   ```

2. Provide the names of these Secrets in your `DatadogAgent` resource:

   ```yaml
   apiVersion: datadoghq.com/v2alpha1
   kind: DatadogAgent
   metadata:
     name: datadog
   spec:
     global:
       credentials:
         apiSecret:
           secretName: datadog-api-secret
           keyName: api-key
         appSecret:
           secretName: datadog-app-secret
           keyName: app-key
     # ...
   ```



**Note**: You can also use the same Secret to store both credentials:

```yaml
---
apiVersion: v1
kind: Secret
metadata:
  name: datadog-secret
data:
  api_key: <DATADOG_API_KEY>
  app_key: <DATADOG_APP_KEY>
```

Then, in your `DatadogAgent` resource:

```yaml
apiVersion: datadoghq.com/v2alpha1
kind: DatadogAgent
metadata:
  name: datadog
spec:
  global:
    credentials:
      apiSecret:
        secretName: datadog-secret
        keyName: api-key
      appSecret:
        secretName: datadog-secret
        keyName: app-key
  # ...
```
## Use the secret backend

The Operator uses its own [secret backend][1], separate from the Agents' backend, to retrieve its credentials and secret references in resources such as `DatadogGenericResource`.

To use the Operator's [secret-generic-connector][6], set `-secretBackendType` on the Operator container, for example `-secretBackendType=k8s.secrets`. If the backend needs configuration, pass it as JSON with `-secretBackendConfig`. See [backend setup and handle formats][5] for the available types. With the `datadog-operator` Helm chart, set `secretBackend.type` and `secretBackend.config`.

**Note**: The secret-generic-connector backend requires Datadog Operator v1.32+.

### Deploy the Datadog Operator with the secret backend

To use a custom command, set `-secretBackendCommand` and `-secretBackendArgs`. With the `datadog-operator` Helm chart, set `secretBackend.command` and `secretBackend.arguments`, as shown in step 2. If both a custom command and `-secretBackendType` are set, the Operator uses the custom command.

1. Create a Datadog Operator container image that contains the secret backend command.

   If you'd like to build your own, the following Dockerfile example takes the `latest` image as the base image and copies the `my-secret-backend.sh` script file:

   ```Dockerfile
   FROM gcr.io/datadoghq/operator:latest
   COPY ./my-secret-backend.sh /my-secret-backend.sh
   RUN chmod 755 /my-secret-backend.sh
   ```

```yaml
---
apiVersion: v1
kind: Secret
metadata:
  name: test-secret
data:
  api_key: <api-key>
  app_key: <app-key>
```

   ```shell
   docker build -t datadog-operator-with-secret-backend:latest .
   ```

2. Install or update the Datadog Operator deployment with the `.Values.secretBackend.command` parameter set to the secret backend command path (inside the container). If you are using a custom image, update the image.

   ```shell
   $ helm [install|upgrade] dd-operator --set "secretBackend.command=/my-secret-backend.sh" --set "image.repository=datadog-operator-with-secret-backend" ./chart/datadog-operator
   ```

### Using the secret helper

**Note**: Requires Datadog Operator v0.5.0+.

Kubernetes supports exposing Secrets as files inside a pod. Datadog provides a helper script in the Datadog Operator image to read the Secrets from files.

1. Mount the Secret in the Operator container. For example, you can mount it at `/etc/secret-volume`. 

2. Install or update the Datadog Operator deployment with the `.Values.secretBackend.command` parameter set to `/readsecret.sh` and the `.Values.secretBackend.arguments` parameter set to `/etc/secret-volume`:

   ```shell
   helm [install|upgrade] dd-operator --set "secretBackend.command=/readsecret.sh" --set "secretBackend.arguments=/etc/secret-volume" ./chart/datadog-operator
   ```

**Note**: `/readsecret.sh` reads the files with the embedded [secret-generic-connector][6] `k8s.file` backend. Secret handles must resolve inside the configured directory (for example, `ENC[../other/key]` is rejected), and each secret file is limited to 8 KiB.

Each handle is a file path in that directory. For example, `ENC[tls.key]` and `ENC[/etc/secret-volume/tls.key]` both read `/etc/secret-volume/tls.key`.

### Deploying Agent components using the secret backend feature with the DatadogAgent

**Note**: Requires Datadog Operator v1.11+.

#### With a custom script

If you are using a custom script, create a Datadog Agent (or Cluster Agent) image and specify credentials using `ENC[<placeholder>]`, and specify the secret backend command in `spec.global.secretBackend.command`:

   ```yaml
   apiVersion: datadoghq.com/v2alpha1
   kind: DatadogAgent
   metadata:
     name: datadog
   spec:
     global:
       credentials:
         apiKey: ENC[<api-key-secret-id>]
         appKey: ENC[<app-key-secret-id>]
       secretBackend:
         command: "/my-secret-backend.sh"
     # ...
   ```

The environment variable `DD_SECRET_BACKEND_COMMAND` from this configuration is automatically applied to all the deployed components: node Agent, Cluster Agent, and Cluster Checks Runners. Ensure the image you are using for all the components includes your command.

#### With the helper function

For convenience, the Datadog Agent and its sibling Cluster Agent images include a `readsecret_multiple_providers.sh` [helper function][2] that can be used to read from both files as well as Kubernetes Secrets. After you create the Secret, set `spec.global.secretBackend.command` to `"/readsecret_multiple_providers.sh"`.

For instance, to use the secret backend for the Agent and Cluster Agent, create a Secret called "test-secret":

`kubectl create secret generic test-secret --from-literal=api_key='<api-key>' --from-literal=app_key='<app-key>'`

And then set the DatadogAgent spec:

```yaml
apiVersion: datadoghq.com/v2alpha1
kind: DatadogAgent
metadata:
  name: datadog
spec:
  global:
    secretBackend:
      command: "/readsecret_multiple_providers.sh"
    credentials:
      apiKey: ENC[k8s_secret@default/test-secret/api_key]
      appKey: ENC[k8s_secret@default/test-secret/app_key]
```

#### With secret management solutions

Datadog Agent also can be integrated with other secret management solutions, such as AWS Secrets Manager, HashiCorp Vault, GCP Secret Manager and more. Configurations depend on each backend type. Please see the [instructions][5] for more information.

## Secret references in resources

**Note**: Requires Datadog Operator v1.34+.

Configure the [Operator secret backend](#use-the-secret-backend) and set `DD_RESOURCE_SECRET_REFERENCES_ENABLED=true` (or `-resourceSecretReferencesEnabled`) on the Operator, or `secretBackend.resourceReferences.enabled: true` with the Helm chart, then use `ENC[<handle>]` as an entire string value anywhere in a `DatadogGenericResource` `spec.jsonSpec`. Spaces and tabs around `ENC[...]` are allowed. Strings with other text, such as `"token ENC[<handle>]"`, and JSON object keys are left unchanged.

The Operator sends resolved values to Datadog and keeps only the references in Kubernetes. These values are kept out of status, events, and logs. If a secret can't be retrieved, references are not enabled, or no backend is configured, the Operator doesn't change the resource in Datadog, reports an error on the Kubernetes resource, and retries. Retries start at the requeue period (`DD_GENERIC_RESOURCE_REQUEUE_PERIOD` or `-datadogGenericResourceRequeuePeriod`, 60 seconds by default) and roughly double after each failure, up to 15 minutes. A successful retrieval, a change to the resource's spec, or an Operator restart resets the delay. Deleting a resource doesn't require access to secrets.

> [!WARNING]
> Users who can view the resulting configuration in Datadog, such as a Synthetics test or a monitor, can see resolved values. See [Secret access for resources](#secret-access-for-resources) for which secrets a resource can reference and how to limit who can use them.

Secrets are retrieved at each create, update, and force sync. The Operator caches retrieved values in memory and uses them for 5 minutes, so resources that reference the same secret don't each retrieve it again. Failed retrievals aren't cached. A changed secret reaches Datadog at the next force sync after the cached value expires, and editing a resource before then still sends the cached value. The same applies to a deleted or revoked secret, which keeps resolving until its cached value expires. To change how long cached values are used, set `DD_SECRET_CACHE_TTL` (or `-secretCacheTTL`), for example to `1m`. Set it to `0` to turn off the cache, so changes and deletions apply at the next retrieval. `-secretRefreshInterval` only applies to the Operator's own API and application keys.

### Secret access for resources

The Operator retrieves secrets with its own backend permissions, not those of the user who created the resource. The rules in this section don't apply to the Operator's own API and application keys.

With the `k8s.secrets` backend, a resource can by default only reference Secrets in its own namespace, using the `ENC[<namespace>/<secret-name>;<key>]` format. The namespace is required even for Secrets in the resource's own namespace. To also allow Secrets from other namespaces, set the Operator flag `-secretAllowedNamespaces=<ns1>,<ns2>`, or `secretBackend.allowedNamespaces` with the Helm chart. Every resource can then reference Secrets in those namespaces. Denied references are reported on the resource, and no secret is retrieved.

Other backends, and custom commands such as `/readsecret.sh`, have no namespace rules. A resource can reference any secret the Operator's backend can read, so give the backend access only to the secrets that the Operator and its resources need. For example, with `/readsecret.sh`, any resource can read every file in the mounted directory, so mount only the Secrets that are needed.

`-secretAllowedNamespaces` only works with the `k8s.secrets` backend and no custom command. If it's set in any other setup, or contains an invalid namespace name, the Operator logs an error and doesn't retrieve secrets for any resource. Resources without secret references aren't affected.

Anyone who can create a supported resource in a namespace can use every secret that namespace is allowed to reference, so use Kubernetes RBAC to control who can create these resources.

## Additional notes

### ServiceAccount permissions

The `"/readsecret_multiple_providers.sh"` helper enables the Agent to directly read Kubernetes Secrets across both its own and other namespaces. Ensure that the associated ServiceAccount has the necessary permissions by assigning the appropriate Roles and RoleBindings. You can set these manually, or by using the following options:

- `global.secretBackend.enableGlobalPermissions`: Determines if a ClusterRole is created that enables the Agents to read **all** Kubernetes Secrets.

   ```yaml
   apiVersion: datadoghq.com/v2alpha1
   kind: DatadogAgent
   metadata:
     name: datadog
   spec:
     global:
       secretBackend:
         command: "/readsecret_multiple_providers.sh"
         enableGlobalPermissions: true
   # ...
   ```

- `global.secretBackend.roles`: Replaces `enableGlobalPermissions`, detailing the list of namespace/secrets to which the Agents should have access.

   ```yaml
   apiVersion: datadoghq.com/v2alpha1
   kind: DatadogAgent
   metadata:
     name: datadog
   spec:
     global:
       secretBackend:
         command: "/readsecret_multiple_providers.sh"
         roles:
         - namespace: rabbitmq-system
           secrets:
           - "rabbitmqcluster-sample-default-user"
   # ...
   ```

   In this example, a Role is created granting read access to the Secret `rabbitmqcluster-sample-default-user` in the `rabbitmq-system` namespace.

   **Note**: Each namespace in the `roles` list must also be configured in the `WATCH_NAMESPACE` or `DD_AGENT_WATCH_NAMESPACE` environment variable on the Datadog Operator deployment.

### Secret backend configuration options

For the Agent and Cluster Agent, there are other configuration options for the secret backend command:
  * `global.secretBackend.args`: These arguments are supplied to the command when the Agent executes the secret backend command.
  * `global.secretBackend.timeout`: Secret backend execution timeout in seconds. The default value is 30 seconds.

For versions prior to Operator 1.11, `spec.global.secretBackend` is unavailable. You should follow [these instructions][3] instead.

[1]: https://docs.datadoghq.com/agent/guide/secrets-management
[2]: https://docs.datadoghq.com/agent/guide/secrets-management/?tab=linux#script-for-reading-from-multiple-secret-providers
[3]: https://github.com/DataDog/datadog-operator/blob/2bbda7adace27de3d397b3d76d87fbd49fa304e3/docs/secret_management.md#how-to-deploy-the-agent-components-using-the-secret-backend-feature-with-datadogagent
[4]: https://kubernetes.io/docs/concepts/configuration/secret/
[5]: https://docs.datadoghq.com/agent/configuration/secrets-management
[6]: https://github.com/DataDog/datadog-agent/tree/main/cmd/secret-generic-connector

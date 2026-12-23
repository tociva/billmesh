#!/bin/sh
set -eu

fail() { echo "Kubernetes deployment contract failed: $*" >&2; exit 1; }
command -v helm >/dev/null 2>&1 || fail 'helm is required'

root=$(CDPATH= cd -- "$(dirname "$0")/../../.." && pwd)
chart=$root/deploy/charts/billmesh-api
workflow=$root/.github/workflows/api-deploy.yml
development_workflow=$root/.github/workflows/api-development-deploy.yml
production_workflow=$root/.github/workflows/api-production-deploy.yml
rollback_workflow=$root/.github/workflows/api-development-rollback.yml
admin_deploy_workflow=$root/.github/workflows/admin-deploy.yml
admin_development_workflow=$root/.github/workflows/deploy-admin-development.yml
admin_production_workflow=$root/.github/workflows/deploy-admin-production.yml
console_workflow=$root/.github/workflows/deploy-console-development.yml
repository=123456789012.dkr.ecr.ap-south-1.amazonaws.com/billmesh/api
digest=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
temporary_dir=$(mktemp -d)
trap 'rm -rf "$temporary_dir"' EXIT HUP INT TERM

for environment in development production; do
  values=$root/deploy/environments/$environment/api.values.yaml
  routing=$root/deploy/environments/$environment/routing-services.yaml
  rbac=$root/deploy/environments/$environment/deployer-rbac.yaml
  namespace=billmesh-$environment
  rendered=$temporary_dir/$environment.yaml

  helm lint "$chart" --values "$values" --set-string image.repository="$repository" --set-string image.digest="$digest" >/dev/null
  helm template billmesh-api "$chart" --namespace "$namespace" --values "$values" --set-string image.repository="$repository" --set-string image.digest="$digest" --set-string revision=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa >"$rendered"

  [ "$(grep -c '^kind: Deployment$' "$rendered")" -eq 2 ] || fail "$environment requires API and worker Deployments"
  grep -Fq 'kind: Job' "$rendered" || fail "$environment migration Job is missing"
  ! grep -Eq '^kind: Service$' "$rendered" || fail "Helm must not own $environment routing Services"
  [ "$(grep -c '^kind: Service$' "$routing")" -eq 2 ] || fail "$environment administrator bootstrap must own both routing Services"
  [ "$(grep -c "namespace: $namespace" "$routing")" -eq 2 ] || fail "$environment routing Services use the wrong namespace"
  grep -Fq 'name: billmesh-api' "$routing" || fail "$environment API Service is missing"
  grep -Fq 'name: billmesh-api-worker-metrics' "$routing" || fail "$environment worker metrics Service is missing"
  [ "$(grep -c 'type: ClusterIP' "$routing")" -eq 2 ] || fail "$environment routing Services must be ClusterIP"
  [ "$(grep -c 'app.kubernetes.io/component: api' "$routing")" -eq 2 ] || fail "$environment API Service labels and selector do not match"
  [ "$(grep -c 'app.kubernetes.io/component: worker' "$routing")" -eq 2 ] || fail "$environment worker Service labels and selector do not match"
  grep -Fq 'resources: [services]' "$rbac" || fail "$environment deployer cannot read routing Services"
  grep -Fq 'verbs: [get, list, watch]' "$rbac" || fail "$environment routing Service access is not read-only"
  ! grep -Fq 'resources: [networkpolicies]' "$rbac" || fail "$environment deployer must not mutate NetworkPolicies"

  grep -Fq 'helm.sh/hook: pre-install,pre-upgrade' "$rendered" || fail "$environment migration does not block installs and upgrades"
  grep -Fq "image: \"$repository@$digest\"" "$rendered" || fail "$environment image is not digest pinned"
  [ "$(grep -c 'name: billmesh-api-runtime' "$rendered")" -eq 3 ] || fail "$environment runtime Secret must be referenced by every workload"
  grep -Fq 'runAsUser: 10001' "$rendered" || fail "$environment container UID contract is missing"
  grep -Fq 'automountServiceAccountToken: false' "$rendered" || fail "$environment service-account tokens are enabled"
  grep -Fq 'readOnlyRootFilesystem: true' "$rendered" || fail "$environment read-only root filesystem is missing"
  grep -Fq 'allowPrivilegeEscalation: false' "$rendered" || fail "$environment privilege escalation is enabled"
  grep -Fq 'drop:' "$rendered" || fail "$environment capability drop is missing"

  for forbidden in 'kind: Ingress' 'kind: HTTPRoute' 'type: LoadBalancer' 'type: NodePort' 'hostPath:'; do
    ! grep -Fq "$forbidden" "$rendered" || fail "$environment forbidden manifest content: $forbidden"
  done
done

! grep -Fq "'create services'" "$workflow" || fail 'deployment workflow must not require Service creation'
! grep -Fq "'patch services'" "$workflow" || fail 'deployment workflow must not require Service mutation'
grep -Fq 'uses: ./.github/workflows/api-deploy.yml' "$development_workflow" || fail 'development deployment must call the reusable deployment workflow'
grep -Fq 'target_environment: development' "$development_workflow" || fail 'development deployment must hard-code its target environment'
grep -Fq 'description: Type DEPLOY' "$development_workflow" || fail 'development deployment must request the development confirmation phrase'
grep -Fq 'uses: ./.github/workflows/api-deploy.yml' "$production_workflow" || fail 'production deployment must call the reusable deployment workflow'
grep -Fq 'target_environment: production' "$production_workflow" || fail 'production deployment must hard-code its target environment'
grep -Fq 'description: Type DEPLOY PRODUCTION' "$production_workflow" || fail 'production deployment must request the production confirmation phrase'
grep -Fq 'environment: billmesh-${{ inputs.target_environment }}-api' "$workflow" || fail 'deployment workflow must select the protected environment dynamically'
grep -Fq 'deploy/environments/${TARGET_ENVIRONMENT}/api.values.yaml' "$workflow" || fail 'deployment workflow must select environment Helm values dynamically'
grep -Fq 'DATABASE_SCHEMA: ${{ vars.DATABASE_SCHEMA }}' "$workflow" || fail 'deployment workflow must pass the application schema independently from DATABASE_URL'
grep -Fq "expected_confirm='DEPLOY PRODUCTION'" "$workflow" || fail 'reusable deployment workflow must enforce the production confirmation phrase'
grep -Fq 'environment: billmesh-${{ inputs.target_environment }}-api' "$rollback_workflow" || fail 'rollback workflow must select the protected environment dynamically'
grep -Fq "expected_confirm='ROLLBACK PRODUCTION'" "$rollback_workflow" || fail 'production rollback requires a distinct confirmation phrase'
grep -Fq 'uses: ./.github/workflows/admin-deploy.yml' "$admin_development_workflow" || fail 'admin development deployment must call the reusable deployment workflow'
grep -Fq 'target_environment: development' "$admin_development_workflow" || fail 'admin development deployment must hard-code its target environment'
grep -Fq 'tag=web-admin-${manifest.version}' "$admin_development_workflow" || fail 'admin development releases must use web-admin version tags'
grep -Fq 'needs: [release, deploy]' "$admin_development_workflow" || fail 'admin release tags must wait for a successful development deployment'
grep -Fq 'uses: ./.github/workflows/admin-deploy.yml' "$admin_production_workflow" || fail 'admin production deployment must call the reusable deployment workflow'
grep -Fq 'target_environment: production' "$admin_production_workflow" || fail 'admin production deployment must hard-code its target environment'
grep -Fq 'description: Type DEPLOY PRODUCTION' "$admin_production_workflow" || fail 'admin production deployment must request the production confirmation phrase'
grep -Fq 'Release tag must match web-admin-X.Y.Z.' "$admin_production_workflow" || fail 'admin production deployment must validate the selected release tag'
! grep -Fq 'git push' "$admin_production_workflow" || fail 'admin production deployment must not mutate Git history'
grep -Fq 'environment: ${{ inputs.target_environment }}-admin' "$admin_deploy_workflow" || fail 'reusable admin deployment must select the protected environment dynamically'
grep -Fq 'environment: ${{ inputs.target_environment }}-console' "$console_workflow" || fail 'console workflow must select the protected environment dynamically'
echo 'Kubernetes deployment contracts passed.'

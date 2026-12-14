# Billmesh production AWS deployment role

This Terraform stack is deployment-only. It reads the existing account-wide
GitHub OIDC provider and shared `billmesh/api` ECR repository, then creates only
the production GitHub deployment role and its ECR read/scan policy.

It does not own or create:

- the GitHub OIDC provider;
- an ECR repository;
- an image build or publication role;
- Kubernetes, database, Cloudflare, or Razorpay resources.

## Configure

```sh
test -f terraform.tfvars || cp terraform.tfvars.example terraform.tfvars
```

Replace the GitHub numeric IDs in `terraform.tfvars`. Like the current
development stack, this stack uses ignored local Terraform state. Keep the
state file protected and do not commit or copy it between environments.

## Validate and apply

```sh
terraform fmt -check
terraform init
terraform validate
terraform plan
terraform apply
```

The plan must create exactly `aws_iam_role.github_deploy` and
`aws_iam_role_policy.github_deploy`. The OIDC provider and ECR repository must
appear only as data sources.

After apply, return to the repository root and synchronize the non-secret AWS
outputs into the ignored production source:

```sh
./tools/api/ci/bootstrap-production-config.sh
./tools/api/ci/validate-environment.sh production
```

Validation will continue to reject any unrelated production placeholders until
the Kubernetes, database, IdNest, Cloudflare, and Razorpay configuration is
complete.

When remote state is introduced, migrate development and production together
to the approved backend convention, using separate state keys and locking. Do
not add a production-only backend placeholder to this stack.

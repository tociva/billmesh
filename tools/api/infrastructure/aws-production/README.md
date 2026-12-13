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
cp terraform.tfvars.example terraform.tfvars
cp backend.hcl.example backend.hcl
```

Replace the GitHub numeric IDs in `terraform.tfvars`. Configure `backend.hcl`
for the independent production state. The state bucket must already exist and
have versioning, encryption, public-access blocking, and tightly scoped operator
access enabled.

## Validate and apply

```sh
terraform fmt -check
terraform init -backend-config=backend.hcl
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

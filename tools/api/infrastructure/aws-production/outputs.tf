output "aws_account_id" {
  description = "AWS account containing the shared ECR repository and production deploy role."
  value       = data.aws_caller_identity.current.account_id
}

output "aws_region" {
  description = "AWS region containing the shared ECR repository."
  value       = var.aws_region
}

output "ecr_repository" {
  description = "Existing immutable ECR repository used for production deployment."
  value       = data.aws_ecr_repository.api.name
}

output "aws_deploy_role_arn" {
  description = "Production-only GitHub Actions deployment role ARN."
  value       = aws_iam_role.github_deploy.arn
}

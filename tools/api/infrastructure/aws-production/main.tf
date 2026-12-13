data "aws_caller_identity" "current" {}

data "aws_iam_openid_connect_provider" "github" {
  url = "https://token.actions.githubusercontent.com"

  lifecycle {
    postcondition {
      condition     = contains(self.client_id_list, "sts.amazonaws.com")
      error_message = "The existing GitHub OIDC provider must allow sts.amazonaws.com."
    }
  }
}

data "aws_ecr_repository" "api" {
  name = var.ecr_repository_name
}

locals {
  deploy_environment_name         = "billmesh-production-api"
  deploy_role_name                = "billmesh-api-production-deploy"
  github_repository_parts         = split("/", var.github_repository)
  github_immutable_subject_prefix = "repo:${local.github_repository_parts[0]}@${var.github_repository_owner_id}/${local.github_repository_parts[1]}@${var.github_repository_id}"
  audience_key                    = "token.actions.githubusercontent.com:aud"
  subject_key                     = "token.actions.githubusercontent.com:sub"
  repository_id_key               = "token.actions.githubusercontent.com:repository_id"
  repository_owner_id_key         = "token.actions.githubusercontent.com:repository_owner_id"
}

data "aws_iam_policy_document" "github_deploy_assume_role" {
  statement {
    sid     = "GitHubProductionEnvironment"
    effect  = "Allow"
    actions = ["sts:AssumeRoleWithWebIdentity"]

    principals {
      type        = "Federated"
      identifiers = [data.aws_iam_openid_connect_provider.github.arn]
    }

    condition {
      test     = "StringEquals"
      variable = local.audience_key
      values   = ["sts.amazonaws.com"]
    }

    condition {
      test     = "StringEquals"
      variable = local.subject_key
      values   = ["${local.github_immutable_subject_prefix}:environment:${local.deploy_environment_name}"]
    }

    condition {
      test     = "StringEquals"
      variable = local.repository_owner_id_key
      values   = [var.github_repository_owner_id]
    }

    condition {
      test     = "StringEquals"
      variable = local.repository_id_key
      values   = [var.github_repository_id]
    }
  }
}

resource "aws_iam_role" "github_deploy" {
  name                 = local.deploy_role_name
  description          = "GitHub Actions role that verifies and deploys Billmesh production images"
  assume_role_policy   = data.aws_iam_policy_document.github_deploy_assume_role.json
  max_session_duration = 3600

  lifecycle {
    prevent_destroy = true
  }
}

data "aws_iam_policy_document" "ecr_deploy" {
  statement {
    sid       = "ECRAuthorization"
    actions   = ["ecr:GetAuthorizationToken"]
    resources = ["*"]
  }

  statement {
    sid = "ReadAndVerifyPublishedImage"
    actions = [
      "ecr:BatchCheckLayerAvailability",
      "ecr:BatchGetImage",
      "ecr:DescribeImageScanFindings",
      "ecr:DescribeImages",
      "ecr:GetDownloadUrlForLayer",
      "ecr:StartImageScan",
    ]
    resources = [data.aws_ecr_repository.api.arn]
  }
}

resource "aws_iam_role_policy" "github_deploy" {
  name   = "${local.deploy_role_name}-ecr"
  role   = aws_iam_role.github_deploy.id
  policy = data.aws_iam_policy_document.ecr_deploy.json
}

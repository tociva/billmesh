variable "aws_region" {
  type    = string
  default = "ap-south-1"

  validation {
    condition     = can(regex("^[a-z]{2}(-gov)?-[a-z]+-[0-9]+$", var.aws_region))
    error_message = "aws_region must be a valid AWS region name."
  }
}

variable "github_repository" {
  type    = string
  default = "tociva/billmesh"

  validation {
    condition     = var.github_repository == "tociva/billmesh"
    error_message = "The production deployment role is restricted to tociva/billmesh."
  }
}

variable "github_repository_owner_id" {
  type = string

  validation {
    condition     = can(regex("^[1-9][0-9]*$", var.github_repository_owner_id))
    error_message = "github_repository_owner_id must be numeric."
  }
}

variable "github_repository_id" {
  type = string

  validation {
    condition     = can(regex("^[1-9][0-9]*$", var.github_repository_id))
    error_message = "github_repository_id must be numeric."
  }
}

variable "ecr_repository_name" {
  type    = string
  default = "billmesh/api"

  validation {
    condition     = var.ecr_repository_name == "billmesh/api"
    error_message = "Production must deploy from the shared billmesh/api repository."
  }
}

variable "tags" {
  type    = map(string)
  default = { Project = "billmesh" }
}

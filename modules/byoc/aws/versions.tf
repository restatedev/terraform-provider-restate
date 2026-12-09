terraform {
  required_version = ">= 1.10"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
    restapi = {
      source  = "Mastercard/restapi"
      version = "3.0.0"
    }
    # Terraform and OpenTofu pick a prerelease only when a constraint names it exactly, and every
    # release so far is a prerelease. Bump this with CHANGELOG.md: tests/provider-version.sh checks both.
    restate = {
      source  = "restatedev/restate"
      version = "0.1.0-beta.2"
    }
  }
}

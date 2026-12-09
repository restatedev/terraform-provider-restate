terraform {
  required_version = ">= 1.10"

  required_providers {
    google = {
      source  = "hashicorp/google"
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

# Credentials come from Application Default Credentials, with rights to change the project's IAM.
provider "google" {
  project = var.project
}

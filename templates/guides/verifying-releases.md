---
page_title: "Verifying Restate BYOK releases"
subcategory: "Guides"
description: |-
  Check with cosign that the release index, the release bundles and the images your BYOK region
  installs were published by Restate.
---

# Verifying Restate BYOK releases

A BYOK region installs Restate's software from three kinds of artifact in the GitHub Container Registry. Restate signs
each of them with [Sigstore](https://www.sigstore.dev/), and every signature is recorded in the public
[Rekor](https://docs.sigstore.dev/logging/overview/) transparency log. You can check all of them with the standard
`cosign` tool, without any Restate software.

| Artifact | Where it is | Signed with | What it proves |
| --- | --- | --- | --- |
| Release index | `ghcr.io/restatedev/restate-release-index:current` | Restate's release index key, held in AWS KMS | The list of releases, and the digest of each release bundle, comes from Restate |
| Release bundle | `ghcr.io/restatedev/restate-release@<digest>` | Keyless, as Restate's release workflow on the `main` branch | The bundle was published by that workflow |
| Image in a release | `ghcr.io/restatedev/restate-release@<digest>` | Keyless, as the same workflow | The image was published by that workflow |

The installer in your region already checks the signature of the release index before it installs anything. The steps
in this guide let you, or your security team, check the same chain independently.

## Before you start

You need these tools:

- [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 2.x
- [oras](https://oras.land/docs/installation) to read the release index
- [imgpkg](https://carvel.dev/imgpkg/docs/latest/install/) to list the images of a release
- `jq`

The registry is public, so no login is needed.

## Step 1: save Restate's public key

Save this key as `release-index-1.pub`. It is the public half of the key that signs the release index. The private
half cannot leave AWS KMS.

```text
-----BEGIN PUBLIC KEY-----
MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEDLJI042Dw6CFIAOzGO1gf/TYGzDG
AOgiSh0FcYLitv9VvDS2lTGOOGsuw5HrGRuH3eRSDRWbypDuO9v72bWsNg==
-----END PUBLIC KEY-----
```

To make sure the key was not changed on its way to you, compare its SHA-256 fingerprint with the value here. Ask your
Restate contact to confirm the value through a second channel, such as a support ticket.

```bash
openssl pkey -pubin -in release-index-1.pub -outform DER | openssl dgst -sha256
# 45f9544b320aec035ef306dd0b6e8c9a408aa2417ed1d3bb40b4a3871a7d4ee9
```

## Step 2: verify the release index

```bash
cosign verify --key release-index-1.pub ghcr.io/restatedev/restate-release-index:current
```

cosign prints the verified payload when the signature is valid and is in the Rekor log. The payload names the digest of
the index that was signed. Any other output, or a non-zero exit code, means that the index is not one Restate signed.

## Step 3: verify a release bundle

Read the index, and find the bundle of the release you want to check. This example takes the newest release:

```bash
dir="$(mktemp -d)"
oras pull ghcr.io/restatedev/restate-release-index:current --output "$dir"
jq '.releases[-1]' "$dir/release-index.json"
```

Each release lists its bundle's `repository` and `digest`. Only releases with `"bundleFormat": 2` carry keyless
signatures. Verify the bundle by its digest:

```bash
bundle="ghcr.io/restatedev/restate-release@$(jq -r '.releases[-1].bundle.digest' "$dir/release-index.json")"
cosign verify \
  --certificate-identity https://github.com/restatedev/restate-cloud/.github/workflows/byok-release.yaml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  "$bundle"
```

The certificate identity is the release workflow on the `main` branch of Restate's repository. A signature made by any
other workflow, branch or person does not match it.

## Step 4: verify the images of a release

The bundle pins each image by digest, and each image is stored beside the bundle in the same repository. Pull the
bundle, then verify every image it lists:

```bash
imgpkg pull -b "$bundle" -o "$dir/bundle"
for digest in $(grep -oE 'sha256:[0-9a-f]{64}' "$dir/bundle/.imgpkg/images.yml" | sort -u); do
  cosign verify \
    --certificate-identity https://github.com/restatedev/restate-cloud/.github/workflows/byok-release.yaml@refs/heads/main \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    "ghcr.io/restatedev/restate-release@$digest" >/dev/null && echo "verified $digest"
done
```

Every digest should print `verified`. Some images come from other publishers, such as Kubernetes components. When a
publisher signs its image, Restate checks that signature before it copies the image into a release. When a publisher
does not sign its image, Restate pins it by digest. In both cases, Restate signs its copy.

## If you mirror the registry

cosign stores each signature under a tag next to the artifact, named after the artifact's digest
(`sha256-<digest>.sig`). A mirror that copies only the release tags does not copy these signature tags, and then
`cosign verify` against the mirror fails. In that case, verify the artifact at `ghcr.io`, and check that your mirror
serves the same digest.

## When Restate changes the key

A new release index key gets the next number, such as `release-index-2`, and Restate publishes it here before it signs
anything with it. Each index signature names its key in the field `keyId` of the second layer of the index artifact.
Keep the old key until Restate tells you that no index is signed with it any more.

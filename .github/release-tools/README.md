# Release helpers and fork release contract

This fork's active release workflow uses the existing GoReleaser image pipeline. It builds the frontend once, keeps the configured Go version, publishes container images, and preserves the repository release notes. The GoReleaser configurations disable binary archives and checksum uploads, so a normal release has no downloadable binary attachments.

Manual releases build the branch or workflow source selected for the dispatch. The `tag` input sets the requested release version; it does not change the application checkout to a historical tag. The runner pins that version locally for GoReleaser. The re-login runtime remains a separate opt-in: only a manual dispatch with `publish_reauth_runtime=true` uploads those runtime attachments.

The `update-version` job verifies the committed application VERSION against the requested release version before building or publishing. A tag push must point to a commit whose `backend/cmd/server/VERSION` already matches the tag. An intentional manual re-release with a different committed VERSION requires `allow_version_mismatch=true`; that override changes the runner's build VERSION and does not rewrite main during a manual dispatch.

Release runs are serialized. Tags must already contain the intended VERSION; no post-release job writes VERSION back to main. Stable release announcements require the explicit manual `notify_release=true` opt-in; prereleases do not announce.

The scripts in this directory retain the upstream matrix planning, provenance verification, and version-mismatch support for independent validation. The active fork workflow does not invoke their `prepare`/matrix pipeline and does not expose the upstream `dry_run` input. Do not dispatch the release workflow to run helper tests: a release dispatch can publish images and update release metadata.

Run the helper checks locally without publication:

```bash
python -m pip install -r .github/release-tools/requirements-release.txt
python -m unittest discover -s .github/release-tools -p 'test_release_matrix.py'
bash -n .github/release-tools/release-images.sh
```

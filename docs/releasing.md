# Releasing sshp

Pushing a tag that matches `v*` runs [`.github/workflows/release.yml`](../.github/workflows/release.yml), which runs GoReleaser (`.goreleaser.yaml`). It builds tarballs for linux and darwin on amd64 and arm64, writes `checksums.txt`, creates the GitHub Release, and pushes the `sshp` cask to `Casks/sshp.rb` in `tspotts/homebrew-sshp`. Nothing else triggers it. Pull requests run `goreleaser check` and a snapshot build (`just release-check`, from the `release-check` job in `ci.yml`), which publish nothing.

Versions are SemVer tags, `vX.Y.Z`, starting at v0.1.0. `sshp -v` prints the tag (the build stamps `main.version`); a `go install ...@v0.1.0` build prints the module version instead, and a plain local build prints `dev`.

## Before the first release (once)

- `tspotts/homebrew-sshp` exists and is public, with a `Casks/` directory or at least a default branch to push to.
- The repository has an Actions secret `HOMEBREW_TAP_TOKEN`: a fine-grained token with Contents read and write on `tspotts/homebrew-sshp` only. Without it the release job fails at the cask step, after the GitHub Release already exists.
- The README still says no release has been tagged. Once v0.1.0 is out, change that paragraph (`test/readme` pins the sentence, so update `TestREADMESaysNoReleaseYet` with it).

## Cutting v0.1.0

1. Be on `main` with everything merged and CI green.
2. Check the pipeline locally with `just release-check`, which runs the two commands below (and stops if goreleaser is missing). It builds all four archives and renders the cask into `dist/` (git-ignored) and publishes nothing:

   ```
   goreleaser check
   goreleaser release --snapshot --clean --skip=publish
   ```

   Look at `dist/homebrew/Casks/sshp.rb`: it should contain the `xattr -dr com.apple.quarantine` step, and `dist/sshp_*_<os>_<arch>/sshp -v` should print the snapshot version.
3. Tag and push. The tag must be annotated, and its message is the release notes shown on the GitHub Release (goreleaser's generated changelog is not used). A lightweight tag, or a tag with an empty message (signed or not), fails the release before anything is published. If you sign the tag, its signature is left out of the notes. Write the notes in the editor:

   ```
   git tag -a v0.1.0
   git push origin v0.1.0
   ```

   or inline, for a short note: `git tag -a v0.1.0 -m "First release: ..."`.

4. Watch the `Release` run in Actions. When it is green, check the GitHub Release has four tarballs and `checksums.txt`, and that the tap has a new commit.
5. Try it: `brew install tspotts/sshp/sshp`, then `sshp -v`. Use the qualified name, because homebrew-core has its own `sshp` formula.
6. Update the README's install paragraph as noted above.

If a release fails part-way, fix the cause and re-run the failed job. If the tag itself was wrong, delete the GitHub Release and the tag (`git push origin :refs/tags/v0.1.0`) and tag again; do not reuse a version that anyone could have installed.

#!/usr/bin/env bash
set -euo pipefail

mkdir dist
echo 'images:' > dist/images.yaml
for component in gateway control-plane migrations; do
    image="ghcr.io/${GITHUB_REPOSITORY,,}-$component"
    sources=()
    for arch in X64 ARM64; do
        digest=$(cat "digests/$component-$arch")
        [[ $digest =~ ^sha256:[a-f0-9]{64}$ ]]
        sources+=("$image@$digest")
    done
    docker buildx imagetools create --tag "$image:$GITHUB_REF_NAME" \
        --metadata-file "$RUNNER_TEMP/$component.json" "${sources[@]}"
    digest=$(jq -er '."containerimage.descriptor".digest' "$RUNNER_TEMP/$component.json")
    [[ $digest =~ ^sha256:[a-f0-9]{64}$ ]]
    docker buildx imagetools inspect --raw "$image@$digest" | jq -e '
        [.manifests[].platform | select(.os == "linux") | .architecture] | sort == ["amd64", "arm64"]'
    key=$component
    if [[ $component == control-plane ]]; then key=controlPlane; fi
    printf '  %s: %s@%s\n' "$key" "$image" "$digest" >> dist/images.yaml
done

for layout in all split gateway-only; do
    name=lyra-compose
    if [[ $layout != all ]]; then name="$name-$layout"; fi
    python3 deploy/package.py --images dist/images.yaml --layout "$layout" --output "$RUNNER_TEMP/$name"
    tar -C "$RUNNER_TEMP" -czf "dist/$name.tar.gz" "$name"
done
helm package deploy/helm/ai-gateway --version "${GITHUB_REF_NAME#v}" --app-version "$GITHUB_REF_NAME" --destination dist
(cd dist && sha256sum lyra-compose*.tar.gz ai-gateway-*.tgz images.yaml > SHA256SUMS)

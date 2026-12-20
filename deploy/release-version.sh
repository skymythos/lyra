set -eu

number='(0|[1-9][0-9]*)'
stable="v${number}\\.${number}\\.${number}"
if [[ $1 =~ ^${stable}$ ]]; then
    echo 'prerelease=false'
elif [[ $1 =~ ^${stable}-ALPHA\.${number}$ ]]; then
    echo 'prerelease=true'
else
    echo 'Expected vMAJOR.MINOR.PATCH or vMAJOR.MINOR.PATCH-ALPHA.N' >&2
    exit 1
fi

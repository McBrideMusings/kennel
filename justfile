# 30m because the suite takes minutes on a loaded machine and go's default stops it at 10m
# Vet, then run the Go tests; extra arguments go to go test (just test -run VaultSync)
test *args:
    go vet ./...
    go test -timeout 30m ./... {{args}}

# Install kennel into ~/go/bin here and on every machine in .env's KENNEL_HOSTS, each built
# for its own OS and CPU, and rsync .env and CLAUDE.local.md to each (CLAUDE.local.md has the setup)
install:
    bash tools/deploy.sh

# Check deploy.sh's OS and CPU mapping
deploy-check:
    bash tools/deploy.sh --self-test

# Check this machine's config, symlinks and shell variables
doctor:
    kennel doctor

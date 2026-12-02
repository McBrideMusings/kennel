# Vet, then run the Go tests; extra arguments go to go test (just test -run VaultSync)
test *args:
    go vet ./...
    go test ./... {{args}}

# Install kennel into ~/go/bin; new shells pick it up through the ~/.zshrc hook
install:
    go install .

# Check this machine's config, symlinks and shell variables
doctor:
    kennel doctor

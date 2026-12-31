#!/bin/sh
# niwa installer
# Downloads and installs the latest niwa release from GitHub.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/tsukumogami/niwa/main/install.sh | sh
#
# Options:
#   --no-modify-path  Skip adding niwa to PATH in shell config files
#   --no-shell-init   Skip adding shell-init delegation to env file
#
# Environment variables:
#   INSTALL_DIR   Override install directory (default: ~/.niwa/bin)
#
# The newest version is the one https://github.com/tsukumogami/niwa/releases/latest
# redirects to, so no GitHub API call and no token is needed. When a step before
# the new binary is in place fails, an installed niwa stays as it was.

# fail stops the script. Only for the steps before the new binary is in place.
fail() {
    printf "Error: %s. Nothing was installed.\n" "$1" >&2
    exit 1
}

# not_written stops the script when the new binary is in place already.
not_written() {
    printf "Error: niwa %s is installed at %s/niwa, but %s could not be written.\n" "$LATEST" "$INSTALL_DIR" "$1" >&2
    exit 1
}

cleanup() {
    if [ -n "$TEMP_DIR" ]; then rm -rf "$TEMP_DIR"; fi
    if [ -n "$STAGE_DIR" ]; then rm -rf "$STAGE_DIR"; fi
}

# download fetches a URL into a file. No redirect may lead it to plain http.
download() {
    curl -fsSL --proto '=https' -o "$1" "$2"
}

main() {
    set -eu

    MODIFY_PATH=true
    NO_SHELL_INIT=false
    for arg in "$@"; do
        case "$arg" in
            --no-modify-path) MODIFY_PATH=false ;;
            --no-shell-init) NO_SHELL_INIT=true ;;
        esac
    done

    REPO="tsukumogami/niwa"
    RELEASES_URL="https://github.com/${REPO}/releases"
    INSTALL_DIR="${INSTALL_DIR:-$HOME/.niwa/bin}"
    NIWA_HOME="${INSTALL_DIR%/bin}"
    ENV_FILE="$NIWA_HOME/env"

    # Detect OS
    OS=$(uname -s | tr '[:upper:]' '[:lower:]')
    case "$OS" in
        linux|darwin) ;;
        *)
            printf "Unsupported OS: %s\n" "$OS" >&2
            exit 1
            ;;
    esac

    # Detect architecture
    ARCH=$(uname -m)
    case "$ARCH" in
        x86_64|amd64) ARCH="amd64" ;;
        aarch64|arm64) ARCH="arm64" ;;
        *)
            printf "Unsupported architecture: %s\n" "$ARCH" >&2
            exit 1
            ;;
    esac

    printf "Detected platform: %s-%s\n" "$OS" "$ARCH"

    # Without a way to check the download, nothing is downloaded.
    if command -v sha256sum >/dev/null 2>&1; then
        sha256() { sha256sum; }
    elif command -v shasum >/dev/null 2>&1; then
        sha256() { shasum -a 256; }
    else
        fail "sha256sum or shasum is needed to check the download; install coreutils (sha256sum) or perl (shasum)"
    fi

    # Get latest release tag, from the address releases/latest redirects to.
    # Both files are then downloaded by this tag, so they belong together even
    # when a newer release comes out meanwhile.
    printf "Fetching latest release...\n"
    LATEST_URL=$(curl -fsSLI --proto '=https' -o /dev/null -w '%{url_effective}' "$RELEASES_URL/latest") ||
        fail "could not learn the newest version of niwa"
    # An address without a tag stays whole here, and its : and / are refused.
    LATEST=${LATEST_URL##*/releases/tag/}
    case "$LATEST" in
        *[!0-9A-Za-z.-]*) LATEST="" ;;
        v[0-9]*.[0-9]*.[0-9]*) ;;
        *) LATEST="" ;;
    esac
    if [ -z "$LATEST" ]; then
        fail "could not learn the newest version of niwa: the address GitHub gave names no version; a network's login page can cause this"
    fi

    printf "Installing niwa %s\n" "$LATEST"

    # Download binary and checksums
    BINARY_NAME="niwa-${OS}-${ARCH}"
    DOWNLOAD_URL="$RELEASES_URL/download/${LATEST}"

    # A signal ends some shells without running the EXIT trap, so each one
    # goes through exit.
    TEMP_DIR=""
    STAGE_DIR=""
    trap cleanup EXIT
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    TEMP_DIR=$(mktemp -d) || fail "could not make a temporary folder"

    printf "Downloading %s...\n" "$BINARY_NAME"
    download "$TEMP_DIR/niwa" "$DOWNLOAD_URL/$BINARY_NAME" ||
        fail "could not download $BINARY_NAME of niwa $LATEST"
    download "$TEMP_DIR/checksums.txt" "$DOWNLOAD_URL/checksums.txt" ||
        fail "could not download checksums.txt of niwa $LATEST"

    # Verify checksum
    printf "Verifying checksum...\n"
    EXPECTED=$(awk -v name="$BINARY_NAME" '$2 == name { print $1; exit }' "$TEMP_DIR/checksums.txt")
    if [ -z "$EXPECTED" ]; then
        fail "checksums.txt of niwa $LATEST has no line for $BINARY_NAME"
    fi
    ACTUAL=$(sha256 < "$TEMP_DIR/niwa" | awk '{ print $1 }')
    if [ "$ACTUAL" != "$EXPECTED" ]; then
        fail "wrong checksum for $BINARY_NAME of niwa $LATEST; run the installer again, and if it happens again, report it at https://github.com/$REPO/issues"
    fi

    # Install. The temporary folder can be on another filesystem, where mv
    # copies. So the copy goes into the install folder first, and the rename
    # there puts the new binary in the old one's place in one step.
    {
        mkdir -p "$INSTALL_DIR" &&
            STAGE_DIR=$(mktemp -d "$INSTALL_DIR/.niwa.XXXXXX") &&
            cp "$TEMP_DIR/niwa" "$STAGE_DIR/niwa" &&
            chmod +x "$STAGE_DIR/niwa" &&
            mv -f "$STAGE_DIR/niwa" "$INSTALL_DIR/niwa"
    } || fail "could not write to $INSTALL_DIR"

    printf "\nniwa %s installed to %s/niwa\n" "$LATEST" "$INSTALL_DIR"

    # Create env file with PATH export (and optional shell-init delegation)
    if [ "$NO_SHELL_INIT" = "true" ]; then
        cat > "$ENV_FILE" << ENVEOF || not_written "$ENV_FILE"
# niwa shell configuration
export PATH="${INSTALL_DIR}:\$PATH"
ENVEOF
    else
        cat > "$ENV_FILE" << ENVEOF || not_written "$ENV_FILE"
# niwa shell configuration
export PATH="${INSTALL_DIR}:\$PATH"
if command -v niwa >/dev/null 2>&1; then
  eval "\$(niwa shell-init auto 2>/dev/null)"
fi
ENVEOF
    fi

    # Configure shell if requested
    if [ "$MODIFY_PATH" = true ]; then
        # $SHELL is unset in non-interactive shells (piped `sh`, CI, containers,
        # cron). Default to empty so an unset value falls through to the `*)`
        # branch below instead of aborting under `set -u`.
        SHELL_NAME=$(basename "${SHELL:-}")

        # Helper function to add source line to a config file (idempotent)
        add_to_config() {
            local config_file="$1"
            local source_line=". \"$ENV_FILE\""

            if [ -f "$config_file" ] && grep -qF "$ENV_FILE" "$config_file" 2>/dev/null; then
                printf "  Already configured: %s\n" "$config_file"
                return 0
            fi

            {
                echo ""
                echo "# niwa"
                echo "$source_line"
            } >> "$config_file" || not_written "$config_file"
            printf "  Configured: %s\n" "$config_file"
        }

        case "$SHELL_NAME" in
            bash)
                printf "Configuring bash...\n"
                if [ -f "$HOME/.bashrc" ]; then
                    add_to_config "$HOME/.bashrc"
                fi
                if [ -f "$HOME/.bash_profile" ]; then
                    add_to_config "$HOME/.bash_profile"
                elif [ -f "$HOME/.profile" ]; then
                    add_to_config "$HOME/.profile"
                else
                    add_to_config "$HOME/.bash_profile"
                fi
                ;;
            zsh)
                printf "Configuring zsh...\n"
                add_to_config "$HOME/.zshenv"
                ;;
            *)
                printf "Unknown shell: %s\n" "$SHELL_NAME"
                printf "Add this to your shell config:\n\n"
                printf "  . \"%s\"\n\n" "$ENV_FILE"
                ;;
        esac

        if [ "$SHELL_NAME" = "bash" ] || [ "$SHELL_NAME" = "zsh" ]; then
            printf "\nTo use niwa now, run:\n"
            printf "  . \"%s\"\n" "$ENV_FILE"
        fi
    else
        printf "\nTo add niwa to your PATH, add this to your shell config:\n"
        printf "  . \"%s\"\n" "$ENV_FILE"
    fi
}

main "$@"

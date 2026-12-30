# Requires GNU make >= 3.81, the version that macOS ships.

TOP := $(dir $(lastword $(MAKEFILE_LIST)))

MODULE := github.com/sortie-ai/sortie
BIN    := sortie

.DEFAULT_GOAL := help

# Without the leading "v", a local build reports the same string as a release.
VERSION ?= $(patsubst v%,%,$(shell git describe --tags --always --dirty 2>/dev/null || echo dev))
COMMIT  ?= $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
DATE    ?= $(shell date -u +%Y-%m-%d)

GO      ?= go
LINTER  ?= golangci-lint
SHELLCHECK ?= shellcheck
GOPLS   ?= gopls
LYCHEE  ?= lychee
NPM     ?= npm

# An unreachable external site must not fail a pull request.
LYCHEE_FLAGS ?= --offline

ACP_VERSION ?= 1.28.0

# The linter sees only the files that compile for one GOOS, so it runs once for
# each one in .goreleaser.yaml.
LINT_GOOS ?= linux darwin windows

GOFLAGS    ?=
LDFLAGS    := -s -w \
    -X main.Version=$(VERSION) \
    -X main.Commit=$(COMMIT) \
    -X main.Date=$(DATE)
BUILDFLAGS ?= -trimpath $(GOFLAGS)

COVERAGE_OUT  ?= coverage.out
COVERAGE_HTML  = $(COVERAGE_OUT:.out=.html)

_COLORS_OK :=
ifeq  ($(NO_COLOR),)
ifeq  ($(CI),)
ifneq ($(TERM),)
ifneq ($(TERM),dumb)
  _COLORS_OK := yes
endif
endif
endif
endif

ifeq ($(_COLORS_OK),yes)
  _ESC   := $(shell printf '\033')
  BOLD   := $(_ESC)[1m
  DIM    := $(_ESC)[2m
  RED    := $(_ESC)[31m
  GREEN  := $(_ESC)[32m
  YELLOW := $(_ESC)[33m
  CYAN   := $(_ESC)[36m
  RESET  := $(_ESC)[0m
else
  _ESC   :=
  BOLD   :=
  DIM    :=
  RED    :=
  GREEN  :=
  YELLOW :=
  CYAN   :=
  RESET  :=
endif

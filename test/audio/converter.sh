# Sourced by the run_*.sh scripts. Sets conv_conf to the deployed asound.conf,
# which picks speexrate_medium (libasound2-plugins) and falls back to ALSA's
# linear converter. ALSA_PLUGIN_DIR, read by alsa-lib, may point at an
# unpacked copy of the plugin.
# shellcheck shell=bash disable=SC2034,SC2154
conv_conf="$(cat "$here/../../deploy/etc/asound.conf")"

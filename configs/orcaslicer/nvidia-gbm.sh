#!/bin/sh
# Docker's NVIDIA hook injects the allocator but omits its GBM loader link.
# Without it Selkies can use NVENC while the desktop falls back to software GL.
cd /usr/lib/x86_64-linux-gnu || exit 1
if [ -e libnvidia-allocator.so.1 ] && [ ! -e gbm/nvidia-drm_gbm.so ]; then
    ln -s ../libnvidia-allocator.so.1 gbm/nvidia-drm_gbm.so
fi

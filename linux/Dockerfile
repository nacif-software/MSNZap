# Builds Wine for Linux on the oldest supported glibc (bookworm, 2.36).
FROM debian:bookworm AS wine-build
RUN apt-get update && apt-get install -y --no-install-recommends \
      bison ca-certificates curl flex gcc gettext libc6-dev make patch perl pkg-config xz-utils \
      libasound2-dev libdbus-1-dev libegl-dev libfontconfig-dev libfreetype-dev libgl-dev \
      libgnutls28-dev libgstreamer1.0-dev libgstreamer-plugins-base1.0-dev libpulse-dev \
      libvulkan-dev libwayland-dev libx11-dev libxcomposite-dev libxcursor-dev libxext-dev \
      libxfixes-dev libxi-dev libxinerama-dev libxkbcommon-dev libxkbregistry-dev libxrandr-dev libxrender-dev \
      libxxf86vm-dev wayland-protocols \
 && rm -rf /var/lib/apt/lists/*
ARG MINGW=llvm-mingw-20261215-ucrt-ubuntu-22.04-x86_64
RUN curl -fsSLo /tmp/mingw.tar.xz https://github.com/mstorsjo/llvm-mingw/releases/download/20261215/$MINGW.tar.xz \
 && echo "7f4e94c4c3a22644d55d161c15c3c0cb4aae2373a83af87e460bb8c0af7058be  /tmp/mingw.tar.xz" | sha256sum -c - \
 && tar -xJf /tmp/mingw.tar.xz -C /opt && mv /opt/$MINGW /opt/llvm-mingw && rm /tmp/mingw.tar.xz
ENV PATH=/opt/llvm-mingw/bin:$PATH

# Runs the built Wine under Xvfb, with the host libraries a desktop usually has.
FROM debian:trixie AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates imagemagick locales procps x11-utils xauth xdotool xvfb \
      libasound2t64 libdbus-1-3 libegl1 libfontconfig1 libfreetype6 libgl1 libgl1-mesa-dri \
      libglx-mesa0 libgnutls30t64 libgstreamer1.0-0 libgstreamer-plugins-base1.0-0 \
      gstreamer1.0-plugins-base gstreamer1.0-plugins-good libpulse0 libwayland-client0 \
      libx11-6 libxcomposite1 libxcursor1 libxext6 libxfixes3 libxi6 libxinerama1 \
      libxkbcommon0 libxrandr2 libxrender1 libxxf86vm1 \
 && sed -i 's/^# *\(en_US.UTF-8\)/\1/' /etc/locale.gen && locale-gen \
 && rm -rf /var/lib/apt/lists/*
ENV LANG=en_US.UTF-8

# Builds the Windows helpers and the icon for the release tarball.
FROM wine-build AS package
RUN apt-get update && apt-get install -y --no-install-recommends python3 python3-pil \
 && rm -rf /var/lib/apt/lists/*

# Runs the launcher end to end under Xvfb with a window manager (see linux/test/e2e.sh).
FROM runtime AS e2e
RUN apt-get update && apt-get install -y --no-install-recommends openbox pulseaudio \
 && rm -rf /var/lib/apt/lists/*

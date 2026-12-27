# A practice Linux server for trying copycat. From the project folder:
#
#   docker build -t testserver testserver
#   docker run -d --name testserver --privileged --tmpfs /run --tmpfs /run/lock \
#     -p 127.0.0.1:2222:22 -p 127.0.0.1:8080:80 testserver
#   ./copycat -p 2222 demo@127.0.0.1:/var/www/html
#
# The passwords are public, so only publish its ports on 127.0.0.1.
FROM debian:stable

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      systemd-sysv dbus openssh-server openssh-sftp-server sudo procps iproute2 nginx python3 \
 && rm -rf /var/lib/apt/lists/*

# demo can use sudo without a password, guest cannot use it at all.
RUN useradd -m -s /bin/bash demo && echo demo:demo | chpasswd \
 && useradd -m -s /bin/bash guest && echo guest:guest | chpasswd \
 && echo 'demo ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/demo

# A website that demo can edit, served by nginx.
RUN rm -f /var/www/html/* \
 && printf '<!doctype html>\n<title>Test server</title>\n<h1>Hello from the test server</h1>\n' > /var/www/html/index.html \
 && chown -R demo:demo /var/www/html

# demo-app always restarts, and broken-app always fails.
RUN printf '[Unit]\nDescription=Example app on port 3000\n[Service]\nUser=demo\nWorkingDirectory=/var/www/html\nExecStart=/usr/bin/python3 -m http.server 3000\nRestart=always\n[Install]\nWantedBy=multi-user.target\n' > /etc/systemd/system/demo-app.service \
 && printf '[Unit]\nDescription=Example app that fails\n[Service]\nExecStart=/bin/sh -c "echo database password is missing; exit 1"\n[Install]\nWantedBy=multi-user.target\n' > /etc/systemd/system/broken-app.service \
 && systemctl enable demo-app broken-app

STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]

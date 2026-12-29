FROM node:26.15.1-bookworm@sha256:46b1474ea201f33d5e7e48161021d9951de265d886ec0e638ebfb430ac3e84be

WORKDIR /opt/pi-roam
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm \
    npm ci --omit=dev --ignore-scripts --no-audit --no-fund

COPY configure.mjs ./
COPY --chmod=0755 start.sh ./

ENV PATH=/opt/pi-roam/node_modules/.bin:$PATH \
    HOME=/home/node

USER node:node
WORKDIR /home/node
EXPOSE 8799
CMD ["/opt/pi-roam/start.sh"]

# Minicondor (central manager, schedd, startd) plus a credd, with the Pelican
# client and transfer plugin upgraded to match the test federation.
ARG HTCONDOR_IMAGE=htcondor/mini:lts
ARG PELICAN_IMAGE=hub.opensciencegrid.org/pelican_platform/origin:v26.0.2

FROM ${PELICAN_IMAGE} AS pelican

FROM ${HTCONDOR_IMAGE}
# stash_plugin and osdf are symlinks to /usr/bin/pelican.
COPY --from=pelican /usr/local/bin/pelican /usr/bin/pelican
COPY 50-credd.conf /etc/condor/config.d/
COPY pelican.yaml /etc/pelican/pelican.yaml
# The credd creates per-user subdirectories here as the condor user.
RUN install -d -m 2770 -o root -g condor /var/lib/condor/oauth_credentials

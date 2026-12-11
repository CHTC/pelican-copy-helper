# The copy helper's client machine. It has no HTCondor installation: the
# helper binary and the Pelican client configuration are bind-mounted by
# compose.yaml, and the test installs an IDTOKEN for submituser at run time.
FROM alpine:3.20
RUN adduser -D submituser
USER submituser
WORKDIR /home/submituser
CMD ["sleep", "infinity"]

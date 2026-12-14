# The Continua image: the static `continua` binary and nothing else. The build context
# is a directory that holds a Linux `continua` binary: `make docker` builds one, or
# unpack a linux release archive.
FROM scratch
COPY continua /continua

# Run as a user without privileges. BuildKit creates the WORKDIR owned by USER, and a
# new named volume takes that owner, so the server can write /data. The image has no
# /tmp, so SQLite writes its temporary files in the working directory.
USER 65532:65532
WORKDIR /data

# The server keeps its data in /data/continua.db. A container is reached on its network
# interface, so the server binds every interface; on that bind it refuses to start
# without CONTINUA_AUTH_TOKEN (`docker run -e CONTINUA_AUTH_TOKEN=<token>`).
ENV CONTINUA_HOME=/data HOST=0.0.0.0
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/continua"]

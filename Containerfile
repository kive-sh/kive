# This is free and unencumbered software released into the public domain.
# Anyone is free to copy, modify, publish, use, compile, sell, or distribute
# this software for any purpose. See the LICENSE file (The Unlicense).

FROM registry.access.redhat.com/ubi9/go-toolset:1.23 AS builder

USER 0
WORKDIR /kive
COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG GIT_HASH=dev
ARG VERSION=dev
RUN CGO_ENABLED=1 go build \
	-ldflags "-X kive/buildinfo.GitHash=${GIT_HASH} -X kive/buildinfo.Version=${VERSION}" \
	-o kive && chmod +x kive

FROM registry.access.redhat.com/ubi9/ubi:latest

# ubi9 ships coreutils-single, which conflicts with coreutils (timeout).
RUN dnf install -y --allowerasing \
	bash \
	ca-certificates \
	coreutils \
	git \
	make \
	openssh-clients \
	openssl \
	python3 \
	rsync \
	sqlite \
	tzdata \
	&& dnf clean all

COPY --from=builder /kive/kive /usr/local/bin/kive

RUN mkdir -p /var/lib/kive
VOLUME /var/lib/kive
EXPOSE 9090

ENTRYPOINT ["kive"]
CMD ["server", "--root", "/var/lib/kive", "--addr", "0.0.0.0:9090"]

# Optional image: the binary, CA certificates for Let's Encrypt, nothing else.
#   docker build -t hidetxt . && docker run -d -p 127.0.0.1:8080:8080 -v hidetxt:/data hidetxt
FROM golang:1.27.4-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=${VERSION}" -o /hidetxt ./cmd/hidetxt \
 && mkdir /data && chown 65532:65532 /data && chmod 700 /data

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /hidetxt /hidetxt
COPY --from=build --chown=65532:65532 --chmod=700 /data /data
USER 65532:65532
ENV HIDETXT_DATA=/data HIDETXT_LISTEN=:8080
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/hidetxt"]
CMD ["serve"]

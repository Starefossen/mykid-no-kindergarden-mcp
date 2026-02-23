FROM gcr.io/distroless/static-debian12:nonroot

ARG TARGETARCH=amd64

COPY binaries/mykid-linux-${TARGETARCH} /app/mykid

WORKDIR /app

EXPOSE 8080

CMD ["./mykid"]

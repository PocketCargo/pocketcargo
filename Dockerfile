FROM gcr.io/distroless/static-debian12:nonroot

COPY pocketcargo /pocketcargo
COPY LICENSE /usr/share/licenses/pocketcargo/LICENSE
COPY THIRD_PARTY_NOTICES.md /usr/share/licenses/pocketcargo/THIRD_PARTY_NOTICES.md
COPY --chown=65532:65532 workspace/ /pb/
WORKDIR /pb
ENV POCKETCARGO_DATA_DIR=/pb/pb_data

EXPOSE 8090

ENTRYPOINT ["/pocketcargo"]
CMD ["serve", "--http=0.0.0.0:8090"]

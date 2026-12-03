FROM python:3.15.2-alpine3.24@sha256:0f9552bb28711333da16915ec146f5e6bb44a7fdac9ced15dc17c2e0206346dd

WORKDIR /app
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
COPY --chown=10001:10001 service.py providers.py proposal.py deterministic.py prompt_packs.py ./
COPY --chown=10001:10001 prompts/ ./prompts/
USER 10001:10001
EXPOSE 8091

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=5 \
  CMD ["python", "-c", "import os, urllib.request; urllib.request.urlopen('http://127.0.0.1:' + (os.getenv('SHIORI_AGENT_PORT', os.getenv('OPENJAM_AGENT_PORT')) or '8091') + '/healthz', timeout=2).close()"]

ENTRYPOINT ["python", "service.py"]

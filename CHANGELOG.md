## 0.2.0 (Unreleased)

FEATURES:

- Instance configuration, one resource per section, with attributes built from Fluxer's
  admin OpenAPI document: `fluxer_instance_sso`, `fluxer_instance_auth`,
  `fluxer_instance_registration`, `fluxer_instance_accounts`, `fluxer_instance_captcha`,
  `fluxer_instance_policy`, `fluxer_instance_media`, `fluxer_instance_notice`,
  `fluxer_instance_voice_p2p`, `fluxer_instance_guild_visits`, `fluxer_instance_push_relay`,
  `fluxer_instance_email`, `fluxer_instance_gif`, `fluxer_instance_youtube`,
  `fluxer_instance_bluesky`, `fluxer_instance_branding` and `fluxer_instance_legal`. Only
  configured attributes are managed; secrets are write-only.
- New resource `fluxer_admin_api_key`: name and ACLs change in place; the key, shown once,
  is kept in state as a sensitive attribute.
- New resource `fluxer_registration_url`: an admin registration link. The label changes
  in place; anything else makes a new link. Destroy revokes and removes it.
- New resource `fluxer_user_acls`: one user's admin permissions, as a whole.
- New resource `fluxer_blocklist_entry`: one entry on any of Fluxer's eight blocklists,
  with the list's stored fields (changed in place where Fluxer allows it).
- New resource `fluxer_limit_config`: trait definitions and limit rules, written as
  overrides of Fluxer's defaults; destroy resets to the defaults.
- New data sources `fluxer_acls` (every admin permission) and `fluxer_user` (a user by ID,
  or the provider key's own account; no personal details).

## 0.1.0 (2026-11-30)

FEATURES:

- New resource `fluxer_voice_region`.
- New resource `fluxer_voice_server`, with a write-only API secret.

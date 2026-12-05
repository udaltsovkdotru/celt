use zed_extension_api as zed;

struct CeltExtension;

impl zed::Extension for CeltExtension {
    fn new() -> Self {
        Self
    }

    fn language_server_command(
        &mut self,
        _language_server_id: &zed::LanguageServerId,
        worktree: &zed::Worktree,
    ) -> zed::Result<zed::Command> {
        // Honor `lsp.celt.binary` (path/arguments) from Zed settings.
        let settings = zed::settings::LspSettings::for_worktree("celt", worktree)?;
        let base = match settings.binary {
            Some(b) => {
                let mut c = zed::Command::new(b.path.unwrap_or_else(|| "celt".to_string()));
                if let Some(args) = b.arguments {
                    c = c.args(args);
                }
                c
            }
            None => zed::Command::new("celt"),
        };
        // celt runs as a language server over stdio via the `lsp` subcommand —
        // but only add it when the user hasn't configured their own args.
        let zed::Command { command, args, env } = base;
        let args = if args.is_empty() {
            vec!["lsp".to_string()]
        } else {
            args
        };
        Ok(zed::Command { command, args, env })
    }
}

zed::register_extension!(CeltExtension);
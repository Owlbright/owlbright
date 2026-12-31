# Owlbright Homebrew tap

Install [Owlbright](https://owlbright.io), a Mac app for chatting with local AI models whose Pilot agent can use your apps, with Homebrew.

Needs a Mac with Apple silicon and macOS 14 Sonoma or later.

## Install

```sh
brew tap owlbright/tap
brew trust --cask owlbright/tap/owlbright
brew install --cask owlbright/tap/owlbright
```

Homebrew 7 and later only load casks from other taps after `brew trust`. On older Homebrew, leave that line out.

### First launch

Owlbright isn't notarized by Apple yet, so macOS blocks the first launch. Allow it once:

1. Open Owlbright. When macOS says it can't verify it, click **Done**.
2. Open **System Settings > Privacy & Security**.
3. Next to "Owlbright was blocked", click **Open Anyway**, then confirm with your password or Touch ID.

On macOS 14 you can instead right-click Owlbright in Applications and choose **Open**.

Every release is signed with the same certificate, so macOS keeps Pilot's permissions after an update.

## Update

```sh
brew upgrade --cask owlbright
```

Owlbright checks GitHub once a day and tells you when a new version is out. Turn that off in Settings > General.

## Uninstall

```sh
brew uninstall --cask owlbright
```

That keeps your chats and settings. To remove them too, including the Pilot helper and the encrypted data folder:

```sh
brew uninstall --zap --cask owlbright
```

The encryption key and API keys stay in your login Keychain under "io.owlbright". Delete them in Keychain Access if you want them gone.

## For maintainers

The cask is updated from the main repository with `scripts/update-tap.sh <version> <path to this checkout>`. See `docs/RELEASE.md` there.

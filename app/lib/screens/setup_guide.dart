import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:share_plus/share_plus.dart';
import 'package:url_launcher/url_launcher.dart';

import '../config.dart';

/// Opens the system share sheet with [text]; [origin] is where an iPad
/// anchors it. A variable so tests can see what would be shared.
Future<void> Function(String text, Rect? origin) shareText = _share;

Future<void> _share(String text, Rect? origin) async {
  await SharePlus.instance.share(ShareParams(text: text, sharePositionOrigin: origin));
}

/// What has to exist before the app can show anything, and how to get
/// there: the daemon on the user's computer, a private network between the
/// two, and a pairing. Porthole is one half of a pair, and a new user who
/// only has the app sees nothing without this.
///
/// Shown in place of the session list while no machine is paired, and from
/// Settings at any time.
class SetupGuide extends StatelessWidget {
  const SetupGuide({super.key, required this.onPair, this.onDemo});

  /// Opens the pairing scanner.
  final VoidCallback onPair;

  /// Adds the demo machine; null hides the offer (a machine is paired).
  final VoidCallback? onDemo;

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context).textTheme;
    final cs = Theme.of(context).colorScheme;
    // The steps scroll; what to do next stays in reach below them.
    return Column(children: [
      Expanded(
        child: ListView(
          padding: const EdgeInsets.fromLTRB(20, 20, 20, 16),
          children: [
            Text('Porthole is a remote for your own computer', style: t.headlineSmall),
            const SizedBox(height: 10),
            Text(
              'This app is one half of Porthole. Your coding agents keep running on your computer, and a small open-source program there, the Porthole daemon, lets this phone see and steer them.',
              style: t.bodyLarge,
            ),
            const SizedBox(height: 8),
            Text(
              'The app has nothing to show until the daemon is installed and this phone is paired with it. Three steps:',
              style: t.bodyMedium?.copyWith(color: cs.onSurfaceVariant),
            ),
            const SizedBox(height: 20),
            _Step(
              number: 1,
              title: 'Install the daemon on your computer',
              children: [
                const Text('On the computer where your agents run, open this page. It has the one command that installs the daemon.'),
                const SizedBox(height: 12),
                const _SetupLink(),
                const SizedBox(height: 8),
                Text('For macOS and Linux, and for Windows through WSL2.', style: t.bodySmall?.copyWith(color: cs.onSurfaceVariant)),
              ],
            ),
            _Step(
              number: 2,
              title: 'Put the phone and the computer on one private network',
              children: [
                const Text('The same Wi-Fi is enough. Away from it, use a private network you have set up between the two.'),
                const SizedBox(height: 8),
                Text(
                  'The daemon never listens on a public address, and your sessions do not pass through anyone else\'s servers.',
                  style: t.bodySmall?.copyWith(color: cs.onSurfaceVariant),
                ),
              ],
            ),
            const _Step(
              number: 3,
              title: 'Pair this phone',
              children: [
                Text('On the computer, run:'),
                SizedBox(height: 8),
                _Command('porthole pair'),
                SizedBox(height: 8),
                Text('It shows a QR code. Scan it with the button below.'),
              ],
            ),
            Text(
              'After that, the sessions running on the computer show up here, and you can start new ones from the phone.',
              style: t.bodyMedium,
            ),
            const SizedBox(height: 4),
            Align(
              alignment: Alignment.centerLeft,
              child: TextButton.icon(
                key: const ValueKey('setup-guide'),
                onPressed: () => launchUrl(Uri.parse(BuildConfig.setupUrl), mode: LaunchMode.externalApplication),
                icon: const Icon(Icons.open_in_new, size: 18),
                label: const Text('Read the full guide'),
              ),
            ),
          ],
        ),
      ),
      Material(
        color: cs.surfaceContainer,
        child: SafeArea(
          top: false,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(20, 12, 20, 12),
            child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.stretch, children: [
              FilledButton.icon(
                key: const ValueKey('setup-pair'),
                onPressed: onPair,
                icon: const Icon(Icons.qr_code_scanner),
                label: const Text('Scan pairing code'),
              ),
              if (onDemo != null) ...[
                const SizedBox(height: 4),
                Row(mainAxisAlignment: MainAxisAlignment.center, children: [
                  Flexible(child: Text('No computer set up yet?', style: t.bodySmall?.copyWith(color: cs.onSurfaceVariant))),
                  TextButton(key: const ValueKey('setup-demo'), onPressed: onDemo, child: const Text('Try the demo')),
                ]),
              ],
            ]),
          ),
        ),
      ),
    ]);
  }
}

/// The guide on a page of its own, for a user who already has a machine.
class SetupGuideScreen extends StatelessWidget {
  const SetupGuideScreen({super.key, required this.onPair});
  final VoidCallback onPair;

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('Set up a computer')),
      body: SetupGuide(onPair: onPair),
    );
  }
}

class _Step extends StatelessWidget {
  const _Step({required this.number, required this.title, required this.children});
  final int number;
  final String title;
  final List<Widget> children;

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context).textTheme;
    final cs = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.only(bottom: 20),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Container(
          width: 28,
          height: 28,
          alignment: Alignment.center,
          decoration: BoxDecoration(color: cs.primary, shape: BoxShape.circle),
          child: Text('$number', style: t.labelLarge?.copyWith(color: cs.onPrimary, fontWeight: FontWeight.w700)),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Padding(padding: const EdgeInsets.only(top: 3), child: Text(title, style: t.titleMedium)),
            const SizedBox(height: 8),
            ...children,
          ]),
        ),
      ]),
    );
  }
}

/// The address to open on the computer, short enough to type, with ways to
/// get it there without typing.
class _SetupLink extends StatelessWidget {
  const _SetupLink();

  @override
  Widget build(BuildContext context) {
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      _Command(
        BuildConfig.setupShortUrl,
        trailing: IconButton(
          key: const ValueKey('setup-copy'),
          tooltip: 'Copy link',
          visualDensity: VisualDensity.compact,
          icon: const Icon(Icons.copy, size: 18),
          onPressed: () async {
            final messenger = ScaffoldMessenger.of(context);
            await Clipboard.setData(const ClipboardData(text: 'https://${BuildConfig.setupShortUrl}'));
            messenger.showSnackBar(const SnackBar(content: Text('Link copied')));
          },
        ),
      ),
      const SizedBox(height: 8),
      Builder(
        builder: (context) => OutlinedButton.icon(
          key: const ValueKey('setup-send'),
          onPressed: () {
            final box = context.findRenderObject() as RenderBox?;
            shareText('Set up Porthole on this computer: https://${BuildConfig.setupShortUrl}', box == null ? null : box.localToGlobal(Offset.zero) & box.size);
          },
          icon: const Icon(Icons.ios_share, size: 18),
          label: const Text('Send to my computer'),
        ),
      ),
    ]);
  }
}

/// Something to type on the computer, in the terminal's own type.
class _Command extends StatelessWidget {
  const _Command(this.text, {this.trailing});
  final String text;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    return Container(
      width: double.infinity,
      padding: EdgeInsets.fromLTRB(12, trailing == null ? 10 : 2, trailing == null ? 12 : 2, trailing == null ? 10 : 2),
      decoration: BoxDecoration(
        color: cs.surfaceContainerHighest,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: cs.outlineVariant),
      ),
      child: Row(children: [
        Expanded(child: SelectableText(text, style: const TextStyle(fontFamily: 'monospace', fontSize: 15))),
        ?trailing,
      ]),
    );
  }
}

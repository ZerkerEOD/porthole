import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:porthole/screens/home.dart';
import 'package:porthole/screens/setup_guide.dart';
import 'package:porthole/store.dart';
import 'package:provider/provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  setUp(() {
    SharedPreferences.setMockInitialValues({});
    FlutterSecureStorage.setMockInitialValues({});
  });

  /// A small phone: what has to stay in reach must fit on it.
  void smallPhone(WidgetTester tester) {
    tester.view.physicalSize = const Size(750, 1334);
    tester.view.devicePixelRatio = 2;
    addTearDown(tester.view.reset);
  }

  testWidgets('with no machine the home screen is the setup guide, with pairing and the demo in reach', (tester) async {
    smallPhone(tester);
    final store = AppStore();
    await store.load();
    await tester.pumpWidget(ChangeNotifierProvider.value(value: store, child: const MaterialApp(home: HomeScreen())));
    await tester.pump();
    expect(find.text('Porthole is a remote for your own computer'), findsOneWidget);
    expect(find.textContaining('one half of Porthole'), findsOneWidget);

    // Not scrolled, on a small phone: both ways forward are on screen.
    final screen = tester.getRect(find.byType(Scaffold));
    for (final key in const ['setup-pair', 'setup-demo']) {
      final r = tester.getRect(find.byKey(ValueKey(key)));
      expect(screen.contains(r.topLeft) && screen.contains(r.bottomRight), isTrue, reason: '$key is on screen');
    }
    expect(find.text('Scan pairing code'), findsOneWidget);
    expect(find.text('Try the demo'), findsOneWidget);

    // The steps are read by scrolling.
    final list = find.byType(Scrollable).first;
    await tester.scrollUntilVisible(find.text('zerkersec.io/porthole'), 150, scrollable: list);
    expect(find.text('Install the daemon on your computer'), findsOneWidget);
    await tester.scrollUntilVisible(find.text('Put the phone and the computer on one private network'), 150, scrollable: list);
    await tester.scrollUntilVisible(find.text('porthole pair'), 150, scrollable: list);
    expect(find.text('Pair this phone'), findsOneWidget);
    await tester.scrollUntilVisible(find.byKey(const ValueKey('setup-guide')), 200, scrollable: find.byType(Scrollable).first);
    expect(find.text('Read the full guide'), findsOneWidget);
  });

  testWidgets('the link can be sent to the computer or copied', (tester) async {
    final shared = <String>[];
    final real = shareText;
    shareText = (text, origin) async => shared.add(text);
    addTearDown(() => shareText = real);
    String? copied;
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(SystemChannels.platform, (call) async {
      if (call.method == 'Clipboard.setData') copied = (call.arguments as Map)['text'] as String?;
      return null;
    });
    addTearDown(() => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(SystemChannels.platform, null));

    var paired = 0;
    await tester.pumpWidget(MaterialApp(home: SetupGuideScreen(onPair: () => paired++)));
    expect(find.text('Set up a computer'), findsOneWidget);
    expect(find.byKey(const ValueKey('setup-demo')), findsNothing, reason: 'no demo offer for someone who came from Settings');

    await tester.tap(find.byKey(const ValueKey('setup-send')));
    await tester.pump();
    expect(shared.single, 'Set up Porthole on this computer: https://zerkersec.io/porthole');

    await tester.tap(find.byKey(const ValueKey('setup-copy')));
    await tester.pump();
    expect(copied, 'https://zerkersec.io/porthole');
    expect(find.text('Link copied'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('setup-pair')));
    expect(paired, 1);
  });
}

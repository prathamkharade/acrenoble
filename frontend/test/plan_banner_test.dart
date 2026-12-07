import 'package:app/core/access/org_access.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/widgets/app_shell.dart';
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Access extends OrgAccessController {
  _Access(this.plan);
  final String plan;
  @override
  Future<OrgAccess> build() async => OrgAccess(codes: const {}, planState: plan, planExpiresAt: DateTime(2026, 12, 1));
}

Future<void> _pump(
  WidgetTester t,
  String state, {
  Size size = const Size(320, 568),
  double text = 1.5,
  String lang = 'en',
}) async {
  t.view.physicalSize = size;
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);
  await t.pumpWidget(
    ProviderScope(
      overrides: [orgAccessProvider.overrideWith(() => _Access(state))],
      child: MaterialApp(
        locale: Locale(lang),
        localizationsDelegates: const [
          AppLocalizations.delegate,
          GlobalMaterialLocalizations.delegate,
          GlobalWidgetsLocalizations.delegate,
          GlobalCupertinoLocalizations.delegate,
        ],
        supportedLocales: AppLocalizations.supportedLocales,
        home: MediaQuery(
          data: MediaQueryData(size: size, textScaler: TextScaler.linear(text)),
          child: const Scaffold(
            body: Column(
              children: [
                PlanBanner(),
                Expanded(child: SizedBox()),
              ],
            ),
          ),
        ),
      ),
    ),
  );
  await t.pumpAndSettle();
}

void main() {
  testWidgets('no banner while the plan is fine', (t) async {
    await _pump(t, 'ok');
    expect(find.byKey(const Key('plan-banner')), findsNothing);
  });

  testWidgets('grace: renew-by date (expiry + 14 days)', (t) async {
    await _pump(t, 'grace');
    expect(find.textContaining('2026-12-15'), findsOneWidget);
    expect(t.takeException(), isNull);
  });

  for (final lang in ['en', 'hi']) {
    for (final size in const [Size(320, 568), Size(568, 320), Size(1920, 1080)]) {
      testWidgets('expired: read-only banner fits $size $lang', (t) async {
        await _pump(t, 'expired', size: size, lang: lang);
        expect(find.byKey(const Key('plan-banner')), findsOneWidget);
        expect(find.byIcon(Icons.lock_outline), findsOneWidget);
        expect(t.takeException(), isNull);
      });
    }
  }
}

// The shell keeps every tab's page alive, each with its own floating button. Leaving the shell (sign out, a
// full-screen page) animated heroes over that subtree and Flutter asserted "multiple heroes share the same tag"
// (found by the Android e2e when a second user signed in). Floating buttons carry no hero.
import 'package:app/shared/widgets/adaptive_fab.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  testWidgets('two tabs with floating buttons, then a page transition: no hero clash', (t) async {
    final nav = GlobalKey<NavigatorState>();
    Widget tab(String label) => Scaffold(
      floatingActionButton: AdaptiveFab(onPressed: () {}, icon: Icons.add, label: label),
      body: Text(label),
    );
    await t.pumpWidget(
      MaterialApp(
        navigatorKey: nav,
        home: IndexedStack(index: 0, children: [tab('Today'), tab('Work')]),
      ),
    );
    nav.currentState!.push(MaterialPageRoute<void>(builder: (_) => const Scaffold(body: Text('Sign in'))));
    await t.pumpAndSettle();
    expect(find.text('Sign in'), findsOneWidget);
    expect(t.takeException(), isNull);
  });
}

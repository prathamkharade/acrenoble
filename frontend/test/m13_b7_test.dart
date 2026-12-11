import 'package:app/features/records/presentation/gate_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/l10n/gen/app_localizations_en.dart';
import 'package:app/l10n/gen/app_localizations_hi.dart';
import 'package:flutter_test/flutter_test.dart';

// M13-B7 visitor register: the checklist folding and labels. The screens are in the screen matrix
// (responsive_test "Gate: on site + check-in form", "Gate: all visits + visit edit") and the Android e2e
// (overstay shown, check-in, check-out).
void main() {
  final AppLocalizations en = AppLocalizationsEn(), hi = AppLocalizationsHi();

  test('chk_* toggles fold into checklist, keeping ticks the form did not show', () {
    expect(foldChecks({'name': 'Ravi', 'chk_footbath': true}), {
      'name': 'Ravi',
      'checklist': {'footbath': true},
    });
    expect(foldChecks({'chk_safety_briefing': false}, {'footbath': true}), {
      'checklist': {'footbath': true, 'safety_briefing': false},
    });
    expect(foldChecks({'material_out': 'Crates'}), {
      'material_out': 'Crates',
    }, reason: 'no toggles changed, no checklist');
  });

  test('every checklist item has its own label in both languages', () {
    for (final l in [en, hi]) {
      final labels = {
        for (final k in [...biosecurityChecks, ...safetyChecks]) checkLabel(l, k),
      };
      expect(labels, hasLength(biosecurityChecks.length + safetyChecks.length));
    }
    expect(en.vis_inAt('2026-12-11 10:00'), 'In 2026-12-11 10:00');
  });
}

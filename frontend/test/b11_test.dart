// M10c-B11: web push gate (web only with a VAPID key), plan area labels in the admin panel.
import 'package:app/core/push/push.dart';
import 'package:app/features/admin/presentation/admin_ref.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('push registers on phones, on the web only with a VAPID key, never on desktop', () {
    expect(webPushReady(isWeb: false, platform: TargetPlatform.android, vapidKey: ''), isTrue);
    expect(webPushReady(isWeb: false, platform: TargetPlatform.iOS, vapidKey: ''), isTrue);
    expect(webPushReady(isWeb: false, platform: TargetPlatform.windows, vapidKey: 'k'), isFalse);
    expect(webPushReady(isWeb: true, platform: TargetPlatform.android, vapidKey: ''), isFalse);
    expect(webPushReady(isWeb: true, platform: TargetPlatform.windows, vapidKey: 'BP-public'), isTrue);
  });

  test('plan area limit reads in acres, or hectares for whole hectares', () {
    expect(planAreaLabel(null), 'unlimited');
    expect(planAreaLabel(40 * 4046.8564224), '40 acres (16 ha)');
    expect(planAreaLabel(500000), '50 ha (124 acres)');
    expect(planAreaLabel(2 * 4046.8564224), '2 acres (0.8 ha)');
  });
}

// A sketch that wastes memory in every way that flashhog knows
#include <Servo.h>

const char names[4][16] = { "kitchen", "bathroom", "garage", "garden" };
const int curve[] = { 0, 3, 9, 20, 41, 80, 133, 201, 290, 401, 555, 700, 850, 1023 };
int samples[64];
Servo servo;

void setup() {
  Serial.begin(9600);
  servo.attach(9);
  Serial.println("Hello, this is the weather station");
  Serial.println(F("This one is already in the flash"));
}

void loop() {
  static int i;
  samples[i++ & 63] = analogRead(A0);
  float volt = samples[i & 63] * 5.0 / 1023;
  char line[48];
  sprintf(line, "Sensor %d in the %s", i, names[i & 3]);
  Serial.println(line);
  String text = "Voltage: ";
  text += volt;
  Serial.println(text);
  servo.write(curve[i % 14] / 6);
  if (volt > 4.5) Serial.println("Too much voltage!");
  delay(100);
}

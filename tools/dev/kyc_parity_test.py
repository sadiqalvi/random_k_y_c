"""python3 tools/dev/kyc_parity_test.py"""
import unittest

import kyc_parity as kp


def conf(body="25M", read="120s", send="120s", elements=True):
    size = f"client_max_body_size {body};" if body else ""
    loc = lambda p: f"location {p} {{ set $k kyc-api:8088; proxy_pass http://$k; proxy_read_timeout {read}; proxy_send_timeout {send}; }}"
    other = "location / { proxy_pass http://go-api:8090; proxy_read_timeout 5s; }"  # not KYC: not judged
    api = f"server {{ listen 80; server_name _; {size} {loc('/v1/kyc/')} {other} }}"
    tls = f"server {{ listen 443 ssl; server_name _; {size} {loc('/v1/kyc/')} }}"
    kyc = f"server {{ listen 443 ssl; server_name kyc.pypsx.com; {size} {loc('/kyc/')} {loc('/v1/kyc-elements/') if elements else ''} }}"
    return api + tls + kyc


RUNBOOK = """## Every KYC deploy
sudo docker run -d --name kyc-api x
sudo docker run -d --name kyc-worker x
# kyc_parity: one image
"""


class Parity(unittest.TestCase):
    def test_good(self):
        self.assertEqual(kp.check_nginx(conf()), [])
        self.assertEqual(kp.check_runbook(RUNBOOK), [])

    def test_small_body(self):
        for body in ("9M", "1m", "", "512k"):
            got = kp.check_nginx(conf(body=body))
            self.assertEqual(len(got), 4, (body, got))
            self.assertIn("413", got[0])

    def test_body_edges(self):
        for body in ("10M", "10240k", "0", "1g"):
            self.assertEqual(kp.check_nginx(conf(body=body)), [], body)

    def test_a_location_can_shrink_it(self):
        got = kp.check_nginx(conf().replace("location /kyc/ {", "location /kyc/ { client_max_body_size 2M;"))
        self.assertEqual(len(got), 1)
        self.assertIn("/kyc/", got[0])

    def test_short_timeouts(self):
        self.assertEqual(len(kp.check_nginx(conf(read="60s"))), 4)
        self.assertEqual(len(kp.check_nginx(conf(send="89s"))), 4)
        self.assertEqual(kp.check_nginx(conf(read="90s", send="2m")), [])

    def test_missing_location(self):
        got = kp.check_nginx(conf(elements=False))
        self.assertEqual(got, ["location /v1/kyc-elements/ reaches kyc-api 0 time(s), want 1"])

    def test_comments_and_quotes_are_not_directives(self):
        text = conf(body="").replace("server_name _;", "server_name _; # client_max_body_size 25M;\n")
        self.assertEqual(len(kp.check_nginx(text)), 4)
        self.assertEqual(kp.strip_comments('return 404 "a # b"; # c'), 'return 404 "a # b"; ')

    def test_runbook(self):
        self.assertEqual(len(kp.check_runbook(RUNBOOK.replace("kyc-worker", "other"))), 1)
        self.assertEqual(len(kp.check_runbook(RUNBOOK.replace("one image", "x"))), 1)
        self.assertEqual(len(kp.check_runbook("# kyc_parity: one image")), 1)

    def test_the_repo(self):
        self.assertEqual(kp.check_nginx(kp.CONF.read_text(encoding="utf-8")), [])
        self.assertEqual(kp.check_runbook(kp.RUNBOOK.read_text(encoding="utf-8")), [])


if __name__ == "__main__":
    unittest.main()

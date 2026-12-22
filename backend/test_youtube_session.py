import pathlib,tempfile
import youtube_session as y
from unittest.mock import patch
with tempfile.TemporaryDirectory() as d:
 p=y.SECRET=pathlib.Path(d)/'cookies'
 p.write_text('# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t2000000000\tSAPISID\tfake\n')
 p.chmod(0o600)
 raw=p.read_bytes()
 def stub(self,urls):
  assert urls==['https://www.youtube.com/watch?v=jNQXAC9IVRw'],urls

  assert list(self._ies)==["Youtube"]
  d=dict(id=self.expected,extractor_key='Youtube',age_limit=0,availability='public')
  for attrs in [dict(availability='private'),dict(availability=None),dict(age_limit=18),dict(_type='playlist'),dict(availability='unlisted')]:
   try:self.process_ie_result(dict(d,**attrs))
   except PermissionError:pass
   else:raise AssertionError
  return 0
 with patch.object(y.PublicVideo,'download',stub):
  assert y.run(['--no-plugin-dirs','--ignore-config','--no-remote-components','--dump-json','--','https://youtu.be/jNQXAC9IVRw?list=abc'])==0
 assert p.read_bytes()==raw
print('OK')

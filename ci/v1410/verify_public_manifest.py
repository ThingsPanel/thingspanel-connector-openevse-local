"""Anonymous GHCR index and both child digest verification, no credential output."""
import hashlib, json, urllib.parse, urllib.request

repo = 'thingspanel/thingspanel-connector-openevse-local'
index_pin = 'sha256:31315bd1c2d46f7e07deb17c52c02d2ae93d69d7a7c648dc5b7168de12ca5082'
expected = {
    'amd64': ('sha256:7702836c980fb196cb9dc996b0b74fe9e7ce00f47354d3e694a330a27c8873ce','sha256:b953f7b5f4a39fc379700411fedd6b4e18acf9acd3861e17dc778b8377743d55'),
    'arm64': ('sha256:52e199e5d081df833fb37ccbd3028d8093c3baabb4c4867d3aa2717f6d4f3be5','sha256:dd5bbf6a568cfa88a048055324ec62c6eb5f4c6a68db090508d6654d5dd31288'),
}
class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self,*args,**kwargs):
        raise ValueError('unexpected registry redirect')
opener=urllib.request.build_opener(NoRedirect)
query=urllib.parse.urlencode({'service':'ghcr.io','scope':'repository:'+repo+':pull'})
with opener.open('https://ghcr.io/token?'+query,timeout=30) as response:
    token=json.load(response)['token']
def manifest(digest):
    request=urllib.request.Request(f'https://ghcr.io/v2/{repo}/manifests/{digest}',headers={
        'Authorization':'Bearer '+token,
        'Accept': 'application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json',
    })
    with opener.open(request,timeout=30) as response: content=response.read()
    assert 'sha256:'+hashlib.sha256(content).hexdigest()==digest
    return json.loads(content)
index=manifest(index_pin)
for arch,(child,config) in expected.items():
    match=[m for m in index['manifests'] if m.get('platform',{}).get('architecture')==arch and m.get('platform',{}).get('os')=='linux']
    assert len(match)==1 and match[0]['digest']==child
    assert manifest(child)['config']['digest']==config
    print('PASS public linux/'+arch+' child manifest and config pin')

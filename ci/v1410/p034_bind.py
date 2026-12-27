#!/usr/bin/env python3
from lab_api import *
admin,tenant=init()
catalog=api('GET','/api/v1/plugin/catalog',admin)
installation=next(e['installation'] for e in catalog if e['id']=='openevse-local')
assert installation['state']=='enabled','must be enabled'
plugin=api('GET','/api/v1/service/plugin/info',tenant,query={'service_identifier':'openevse-local'})
plugin_id=plugin.get('id')
assert plugin_id
form=api('GET','/api/v1/service/access/voucher/form',tenant,query={'service_plugin_id':plugin_id})
assert 'transport' in json.dumps(form) and 'host' in json.dumps(form)
cfg={"transport":"ws","host":"172.31.219.240","port":8080,"interval_seconds":1,"timeout_seconds":15,
 "user":"lab-fixture","password":"synthetic-fixture-only"}
voucher=json.dumps(cfg,separators=(',',':'))
access=api('POST','/api/v1/service/access',tenant,{'name':'TP819-LAB-P034','service_plugin_id':plugin_id,'voucher':voucher},headers={'Idempotency-Key':'tp819-lab-p034-access'})
assert access.get('id')
# Only use actual tenant discovery response and stable identity fields.
response=api('GET','/api/v1/service/access/device/list',tenant,query={'voucher':voucher,'page':1,'page_size':10})
records=response.get('list',[])
assert len(records)==1
device=records[0]
protocol=json.loads(device['protocol_config'])
assert device['device_number']==protocol['device_number']==protocol['remote_id'] and not device.get('is_bind',False)
assert set(protocol)=={'remote_id','device_number'}
template=api('POST','/api/v1/device/template',tenant,{'name':'TP819-LAB-P034','description':'Synthetic OpenEVSE WiFi fixture only'})
if isinstance(template,dict) and template.get('id'):tid=template['id']
else:
    hits=[x for x in api('GET','/api/v1/device/template',tenant,query={'name':'TP819-LAB-P034','page':1,'page_size':10})['list'] if x.get('name')=='TP819-LAB-P034']
    assert len(hits)==1; tid=hits[0]['id']
model=json.loads((pathlib.Path(__file__).resolve().parents[2]/'examples/thing-model.json').read_text())
for field in model['telemetry']:
    field=dict(field); field['device_template_id']=tid
    api('POST','/api/v1/device/model/telemetry',tenant,field)
c=api('POST','/api/v1/device_config',tenant,{'name':'TP819-LAB-P034-config','device_type':'1','protocol_type':'MQTT','device_conn_type':'B','device_template_id':tid})
assert c.get('id')
created=api('POST','/api/v1/device/service/access/batch',tenant,{'service_access_id':access['id'],'device_list':[{'device_name':'TP819-LAB-P034','device_number':device['device_number'],'device_config_id':c['id'],'protocol_config':device['protocol_config']}]})
if isinstance(created,list) and len(created)==1:d=created[0]
else:
    hits=[x for x in api('GET','/api/v1/device/list',tenant,query={'name':'TP819-LAB-P034','page':1,'page_size':10})['list'] if x.get('name')=='TP819-LAB-P034']
    assert len(hits)==1; d=hits[0]
assert d.get('id')
# Exact post-delta readings; unchanged fields from the full frame must survive merge.
expected={"current_a":16,"voltage_v":230,"power_w":3680,"pilot_a":16,"elapsed_s":120,"session_energy_kwh":0.5,"total_energy_kwh":123.5,"state":3,"vehicle_connected":1,"manual_override":0,"charger_status":"active"}
save_private('p034-bound-ids.json',{'P034':{'voucher':voucher,'device_id':d['id'],'device_number':device['device_number'],'expected':expected}})
print('P034 actual discovery & bind complete')
